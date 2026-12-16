#include "controller.h"
#include "statemachine.h"
#include "usage.h"
#include "usagedetails.h"
#include "logincopy.h"
#include <QClipboard>
#include <QGuiApplication>
#include <QDateTime>
#include <QFileInfo>
#include <QDir>
#include <QNetworkProxy>
#include <QHostInfo>
#include <QUrl>
#include <utility>
#include <cmath>

namespace {
// Network-only retry schedule; token, API, and certificate failures keep the slower backoff.
constexpr int networkRetrySecs[] = {5, 10, 20, 40, 60, 120, 240, 300};
// Beside the settings file and named after it, so each settings profile keeps its own record.
QString remindersPath(const QString &settingsPath) {
    const QFileInfo settings(settingsPath);
    return settings.absoluteDir().filePath(settings.completeBaseName() + QStringLiteral(".reminders.json"));
}
QString creditsPath(const QString &settingsPath) {
    const QFileInfo settings(settingsPath);
    return settings.absoluteDir().filePath(settings.completeBaseName() + QStringLiteral(".credits.json"));
}
// Diagnostics name extra accounts by their config id only; labels are user text.
QString diagnosticRowName(const QVariantMap &row) {
    const auto account = row.value("account").toMap();
    return Usage::displayName(Usage::providerType(row))
        + (account.isEmpty() ? QString() : ":" + account.value("id").toString());
}
}

Controller::Controller(const QString &configPath, QObject *parent, bool allowAutomaticMigration,
                       ManagedServerOptions serverOptions, CredentialServiceOptions credentialOptions, SshOptions sshOptions,
                       bool startPolling, bool captureMode)
    : QObject(parent), m_settingsService(configPath, allowAutomaticMigration),
      m_reminders(remindersPath(m_settingsService.path())),
      m_creditTracker(captureMode ? QString() : creditsPath(m_settingsService.path())),
      m_startPolling(startPolling), m_captureMode(captureMode), m_sshNetwork(sshOptions),
      m_server(std::move(serverOptions), this),
      m_credentials([&] {
          if (credentialOptions.sshOptions.executablePath.isEmpty()) credentialOptions.sshOptions = sshOptions;
          return std::move(credentialOptions);
      }(), this) {
    const auto &loaded = m_settingsService.value();
    m_mode = loaded.connectionMode; m_url = loaded.url; m_token = loaded.token; m_sshUrl = loaded.sshUrl;
    m_interval = loaded.interval; m_notifications = loaded.notifications;
    m_order = loaded.order;
    if (!m_settingsService.loadError().isEmpty()) m_message = m_settingsService.loadError();
    log("App", "Usage monitor started.");
    if (!m_settingsService.migrationNotice().isEmpty()) log("Settings", m_settingsService.migrationNotice());
    connect(this, &Controller::providersChanged, this, &Controller::providerDirectoryChanged);
    m_poll.setSingleShot(true);
    m_poll.setTimerType(Qt::PreciseTimer);
    connect(&m_poll, &QTimer::timeout, this, [this] { refreshUsage(false); });
    if (m_startPolling) m_poll.start(m_interval * 1000);
    connect(&m_clock, &QTimer::timeout, this, [this] { updateMeterStates(); emit changed(); });
    if (m_startPolling) m_clock.start(30000);
    m_offlineCountdown.setInterval(1000);
    connect(&m_offlineCountdown, &QTimer::timeout, this, [this] {
        if (m_status != ConnectionStatus::Offline || !m_poll.isActive()) m_offlineCountdown.stop();
        emit retrySecondsChanged();
    });
    m_recovery.setSingleShot(true);
    m_recovery.setTimerType(Qt::PreciseTimer);
    connect(&m_recovery, &QTimer::timeout, this, &Controller::runRecoveryStep);
    m_refreshClock.setInterval(1000);
    connect(&m_refreshClock, &QTimer::timeout, this, [this] { sendOwedRefresh(); syncRefreshClock(); emit refreshStatusChanged(); });
    m_localNetwork.setProxy(QNetworkProxy::NoProxy);
    m_server.configure(m_mode, m_token);
    syncConnection();
    // Start a pending HTTPS upgrade at once; version checks wait for its result.
    if (m_startPolling && remoteVerificationPending()) QTimer::singleShot(0, this, [this] { requestUsage(); });
    connect(&m_credentials, &CredentialService::event, this, [this](const QString &message) {
        log(QStringLiteral("Credentials"), message);
    });
    connect(&m_credentials, &CredentialService::checkedChanged, this, [this] { emit settingsChanged(); emit providersChanged(); });
    connect(&m_credentials, &CredentialService::providerRecovered, this, [this](const QVariantMap &replacement) {
        const QString name = replacement.value(QStringLiteral("provider_name")).toString();
        bool replaced = false;
        for (auto &provider : m_providers) {
            if (provider.toMap().value(QStringLiteral("provider_name")).toString() != name) continue;
            provider = replacement;
            replaced = true;
            break;
        }
        if (!replaced) return;
        m_maskedProviders.remove(name);
        retainReadings({replacement}, false);
        const bool restoredVisibility = restoreSignedInProviders();
        m_notificationCenter.resetUsageBaseline(name);
        if (replacement.contains("usage_events")) {
            const auto settings = m_settingsService.value();
            const bool notify = m_notifications && !settings.pinnedHiddenProviders.contains(Usage::rowKey(replacement));
            m_notificationCenter.observeServerEvents(replacement, notify, settings.unusedReminders);
        }
        m_notificationCenter.observeUsage(m_providers, false);
        const bool creditsChanged = m_creditTracker.observeProviders(m_providers, creditConnectionScope());
        updateMeterStates();
        if (restoredVisibility) emit settingsChanged();
        emit providersChanged();
        emit changed();
        if (creditsChanged) emit creditDeltasChanged();
        m_credentials.consider(m_providers);
    });
    connect(&m_server, &ManagedServer::available, this, [this] {
        if (m_mode == "local" && m_request == Request::None && !m_waitingForUsageRetry) requestUsage();
    });
    connect(&m_server, &ManagedServer::unavailable, this, [this](const QString &message, const QString &kind) {
        if (m_mode != "local") return;
        cancelResetRequest();
        cancelAutomationRequest();
        cancel(); m_poll.stop(); m_waitingForUsageRetry = false;
        endRefreshWindow();
        m_status = ConnectionStatus::Offline; m_message = message; m_errorKind = kind;
        dropInvalidCliConsent();
        syncOfflineCountdown();
        // A lost local server masks the raw model like any backend failure. Only
        // an unreachable or unresponsive server is an outage that may keep this
        // session's last reading on the dashboard; an incompatible, rejecting, or
        // replaced peer means those readings are no longer this server's.
        markBackendUnavailable(kind == QStringLiteral("network") || kind == QStringLiteral("timeout"));
        log("Local server", message); emit providersChanged(); emit changed();
    });
    connect(&m_server, &ManagedServer::connectionChanged, this, [this] {
        if (m_mode != QStringLiteral("local")) return;
        cancelResetRequest();
        cancelAutomationRequest();
        m_notificationCenter.resetAutomaticResetBaseline();
        // A new server identity is a new peer: late replies and retained
        // readings from the previous process must not survive it.
        invalidateConnection();
        m_localNetwork.clearConnectionCache();
        syncConnection();
        emit providersChanged(); emit changed();
    });
    connect(&m_server, &ManagedServer::stateChanged, this, [this] {
        if (m_mode != "local" || m_server.isAvailable() || m_server.state() == "failed") return;
        if (m_request != Request::None) cancel();
        if (!m_waitingForUsageRetry) m_poll.stop();
        // Keep an established failure visible while Local mode probes or starts
        // its server. Recovery is complete only after a new snapshot is accepted.
        if (m_status != ConnectionStatus::Offline) {
            m_status = ConnectionStatus::Connecting;
            m_message = QStringLiteral("Preparing the local usage server…");
            m_errorKind.clear();
        }
        syncOfflineCountdown();
        emit changed();
    });
    if (m_startPolling) QTimer::singleShot(0, this, &Controller::refresh);
}

QVariantMap Controller::settings() const {
    QString connectionStatus;
    if (QUrl(m_url).scheme() == QStringLiteral("https")) connectionStatus = m_settingsService.value().remoteCertificate.isEmpty()
        ? QStringLiteral("Encrypted.") : QStringLiteral("Encrypted. The server's identity was verified with your access token.");
    else connectionStatus = m_token.isEmpty() ? QStringLiteral("Not encrypted.")
        : QStringLiteral("Headroom must verify HTTPS before sending the access token.");
    return {{"mode", m_mode}, {"url", m_url}, {"sshUrl", m_sshUrl}, {"hasToken", !m_token.isEmpty()}, {"interval", m_interval},
        {"notifications", m_notifications}, {"unusedReminders", m_settingsService.value().unusedReminders},
        {"trayProvider", m_settingsService.value().trayProvider}, {"showRemaining", showRemaining()}, {"primary", primary()}, {"connectionStatus", connectionStatus},
        {"shareBrowserSignIns", m_settingsService.value().shareBrowserSignIns}, {"browserSharingStatus", m_credentials.sharingStatus()}};
}
QString Controller::connectionStatusName(ConnectionStatus status) {
    switch (status) {
    case ConnectionStatus::Setup: return QStringLiteral("setup");
    case ConnectionStatus::Connecting: return QStringLiteral("connecting");
    case ConnectionStatus::Offline: return QStringLiteral("offline");
    case ConnectionStatus::Ready: return QStringLiteral("ready");
    }
    Q_UNREACHABLE();
}
int Controller::retrySeconds() const {
    return m_poll.isActive() ? (m_poll.remainingTime() + 999) / 1000 : 0;
}
QVariantMap Controller::state() const {
    const auto elapsed = m_lastGood ? QDateTime::currentSecsSinceEpoch() - m_lastGood : 0;
    return {{"status", connectionStatusName(m_status)}, {"message", m_message}, {"loading", m_request != Request::None},
        {"errorKind", m_errorKind}, {"retryAttempt", m_retryAttempt},
        {"retrySeconds", retrySeconds()}, {"lastGood", m_lastGood}, {"age", elapsed}, {"host", QUrl(backendUrl()).host()},
        {"updated", m_lastGood ? (elapsed < 60 ? "Just updated" : QString("Updated %1m ago").arg(elapsed / 60)) : "Awaiting connection"}};
}
QString Controller::backendUrl() const {
    return m_mode == "local" ? m_server.connection().url.toString() : (m_mode == "ssh" ? m_sshUrl : m_url);
}
QString Controller::backendToken() const {
    return m_mode == "local" ? QString::fromUtf8(m_server.connection().token) : (m_mode == "ssh" ? QString() : m_token);
}
QSslCertificate Controller::backendCertificate() const {
    return m_mode == "local" ? m_server.connection().certificate
        : m_mode == "remote" ? QSslCertificate(m_settingsService.value().remoteCertificate.toUtf8()) : QSslCertificate();
}
void Controller::syncConnection() {
    if (m_mode == QStringLiteral("local")) {
        const auto transport = m_server.connection();
        m_credentials.configure(m_mode, transport.url.toString(), QString::fromUtf8(transport.token), transport.certificate, m_settingsService.value().shareBrowserSignIns);
    } else {
        m_credentials.configure(m_mode, backendUrl(), backendToken(), backendCertificate(), m_settingsService.value().shareBrowserSignIns);
    }
}
QString Controller::displayName(const QString &provider) const { return Usage::displayName(provider); }
QVariantMap Controller::loginCopy(const QVariantMap &provider) const {
    return LoginCopy::compose(provider, m_mode, m_credentials.sharingStatus(),
                              m_credentials.checked(provider.value(QStringLiteral("provider_name")).toString()));
}

bool Controller::requiresHttpsUpgrade() const {
    return m_mode == "remote" && !m_token.isEmpty() && QUrl(m_url).scheme() == "http";
}

bool Controller::remoteVerificationPending() const {
    return m_mode == QStringLiteral("remote") && (m_request == Request::Proof || TlsProof::shouldUpgrade(QUrl(m_url), !m_token.isEmpty(),
        QDateTime::currentSecsSinceEpoch(), m_nextUpgradeAttempt));
}

void Controller::verifyRemote(bool upgrade) {
    if (m_request != Request::None || m_mode != QStringLiteral("remote") || m_token.isEmpty()) return;
    startRequest(Request::Proof); m_proofAttempted = true;
    const bool rotation = !backendCertificate().isNull();
    m_nextUpgradeAttempt = QDateTime::currentSecsSinceEpoch() + (upgrade ? 60 : 6 * 3600);
    emit changed();
    const quint64 generation = m_connectionGeneration;
    m_tlsProof.request(QUrl(m_url), m_token.toUtf8(), [this, upgrade, rotation, generation](TlsProof::Result result) {
        if (generation != m_connectionGeneration) return;
        cancel();
        if (!result.verified()) {
            log(QStringLiteral("Connection"), QStringLiteral("Token-verified HTTPS proof did not succeed."));
            if (upgrade) {
                m_providerDirectoryWanted = true;
                fetchWantedProviderDirectory();
                requestUsage();
                return;
            }
            fail(QStringLiteral("The server certificate could not be verified with your access token. Check the server and connection settings."), QStringLiteral("certificate"));
            return;
        }
        auto updated = m_settingsService.value();
        if (upgrade) updated.url = TlsProof::upgradeUrl(QUrl(m_url)).toString();
        updated.remoteCertificate = QString::fromUtf8(result.certificate.toPem());
        const QString error = m_settingsService.save(updated);
        if (!error.isEmpty()) { fail(QStringLiteral("The verified server certificate could not be saved."), QStringLiteral("settings")); return; }
        m_url = m_settingsService.value().url;
        cancelResetRequest();
        cancelAutomationRequest();
        m_notificationCenter.resetAutomaticResetBaseline();
        invalidateConnection(); m_network.clearConnectionCache(); syncConnection();
        log(QStringLiteral("Connection"), upgrade ? QStringLiteral("Connection upgraded to HTTPS.")
            : rotation ? QStringLiteral("The server certificate changed and was verified with your access token.")
                       : QStringLiteral("The server's identity was verified with your access token."));
        emit settingsChanged(); emit providersChanged(); emit changed(); requestUsage();
    });
}

QString Controller::requestName(Request request) {
    switch (request) {
    case Request::None: return QStringLiteral("none");
    case Request::Usage: return QStringLiteral("usage");
    case Request::Refresh: return QStringLiteral("refresh");
    case Request::Proof: return QStringLiteral("proof");
    }
    Q_UNREACHABLE();
}

void Controller::startRequest(Request request) {
    if (m_request != Request::None || request == Request::None)
        reportStateMachineViolation("Controller.Request", requestName(m_request), requestName(request));
    m_request = request;
}

void Controller::cancel() {
    switch (m_request) {
    case Request::None: break;
    case Request::Usage:
    case Request::Refresh:
        if (m_reply) { disconnect(m_reply, nullptr, this, nullptr); m_reply->abort(); m_reply->deleteLater(); m_reply.clear(); }
        break;
    case Request::Proof:
        m_tlsProof.cancel();
        break;
    }
    m_request = Request::None;
}
void Controller::log(const QString &category, const QString &message) {
    // Only developer-authored event summaries belong here. Never pass URLs,
    // headers, response bodies, provider errors, account labels, or credentials.
    m_diagnostics.append(QVariantMap{{"time", QDateTime::currentDateTimeUtc().toString(Qt::ISODate)},
        {"category", category}, {"message", message}});
    while (m_diagnostics.size() > 500) m_diagnostics.removeFirst();
    emit diagnosticsChanged();
}
void Controller::clearDiagnostics() { m_diagnostics.clear(); m_diagnosticAttempts.clear(); emit diagnosticsChanged(); }
QString Controller::diagnosticText() const {
    if (m_diagnostics.isEmpty()) return {};
    QStringList lines;
    lines.append(QString("Headroom %1; desktop PID %2; connection %3; cache refresh %4s; times UTC")
        .arg(QCoreApplication::applicationVersion()).arg(QCoreApplication::applicationPid()).arg(m_mode).arg(m_interval));
    for (const auto &item : m_diagnostics) {
        const auto row = item.toMap();
        lines.append(row["time"].toString() + " [" + row["category"].toString() + "] " + row["message"].toString());
    }
    return lines.join('\n');
}
void Controller::syncOfflineCountdown() {
    if (m_status == ConnectionStatus::Offline && m_poll.isActive()) {
        if (!m_offlineCountdown.isActive()) m_offlineCountdown.start();
    } else {
        m_offlineCountdown.stop();
    }
    emit retrySecondsChanged();
}
void Controller::resetRetry() {
    m_retryAttempt = 0; m_errorKind.clear();
    int seconds = m_interval;
    // A provider the server reports as transiently failed usually recovers on
    // the server's own retry schedule; read its cache a little sooner for a
    // bounded time instead of waiting a full interval to notice.
    if (transientRecoveryActive()) seconds = qMin(m_interval, 15);
    if (m_startPolling) m_poll.start(seconds * 1000);
    syncOfflineCountdown();
}
void Controller::fail(const QString &message, const QString &kind) {
    cancel();
    m_status = ConnectionStatus::Offline; m_message = message; m_errorKind = kind;
    dropInvalidCliConsent();
    m_retryAttempt = qMin(m_retryAttempt + 1, 8);
    endRefreshWindow();
    int seconds;
    if (kind == QStringLiteral("network")) seconds = networkRetrySecs[qMin(m_retryAttempt - 1, 7)];
    else seconds = qMin(m_interval * (1 << m_retryAttempt), qMax(300, m_interval));
    if (m_startPolling) m_poll.start(seconds * 1000);
    syncOfflineCountdown();
    // No backend failure passes old success through the raw model. Only a
    // plain network failure is an outage whose last reading the dashboard may
    // keep; a rejected token or certificate, a redirect, an HTTP error, or a
    // malformed body means the peer may not be the server that produced it.
    markBackendUnavailable(kind == QStringLiteral("network"));
    log("Connection", message + QString(" Retry in %1 seconds.").arg(seconds));
    emit providersChanged(); emit changed();
}
void Controller::refresh() {
    refreshUsage(true);
}
QNetworkRequest Controller::backendRequest(const QUrl &url, const ServerConnection &transport) const {
    QNetworkRequest request(url);
    request.setRawHeader("Accept", "application/json");
    request.setRawHeader("User-Agent", "Headroom/" HEADROOM_VERSION);
    request.setAttribute(QNetworkRequest::RedirectPolicyAttribute, QNetworkRequest::ManualRedirectPolicy);
    request.setTransferTimeout(10000);
    if (!transport.token.isEmpty()) request.setRawHeader("Authorization", "Bearer " + transport.token);
    ServerTransport::secureRequest(request, transport.certificate, m_mode == QStringLiteral("remote"));
    return request;
}
QNetworkAccessManager *Controller::transportNetwork() {
    return m_mode == QStringLiteral("local") ? &m_localNetwork
        : m_mode == QStringLiteral("ssh") ? static_cast<QNetworkAccessManager *>(&m_sshNetwork) : &m_network;
}
void Controller::guardReply(QNetworkReply *reply, const ServerConnection &transport, int deadlineMs, qint64 maximumBytes) {
    connect(reply, &QNetworkReply::sslErrors, reply, [reply](const QList<QSslError> &errors) {
        if (!errors.isEmpty()) reply->setProperty("headroomCertificateErrors", true);
    });
    ServerTransport::requirePinnedPeer(reply, transport.certificate, m_mode == QStringLiteral("remote"));
    auto deadline = new QTimer(reply); deadline->setSingleShot(true);
    connect(deadline, &QTimer::timeout, reply, &QNetworkReply::abort); deadline->start(deadlineMs);
    connect(reply, &QNetworkReply::readyRead, this, [reply, maximumBytes] { if (reply->bytesAvailable() > maximumBytes) reply->abort(); });
}
bool Controller::rejectRedirectOrToken(int status, bool redirected) {
    if (redirected) { fail("The backend redirected the request. Enter its final address in settings.", "api"); return true; }
    if (status == 401 || status == 403) { fail("Your backend rejected the token. Update it in connection settings.", "auth"); return true; }
    return false;
}
void Controller::reportNetworkFailure(bool certificateFailure) {
    if (m_mode == QStringLiteral("remote") && QUrl(m_url).scheme() == QStringLiteral("https") && certificateFailure) {
        if (!m_token.isEmpty() && (!m_proofAttempted || QDateTime::currentSecsSinceEpoch() >= m_nextUpgradeAttempt)) { verifyRemote(false); return; }
        fail(QStringLiteral("The server certificate could not be verified. Check the server and access token; HTTPS will not be downgraded."), QStringLiteral("certificate")); return;
    }
    if (m_mode == "local") {
        m_waitingForUsageRetry = true;
        m_server.reportConnectionFailure();
        fail("Cannot reach the local usage server. Headroom will recheck it before retrying.");
    } else if (m_mode == "ssh") fail("Cannot connect over SSH. Make sure OpenSSH is installed, then check the address, trusted host key, and key or agent authentication.");
    else fail("Cannot reach your backend. Check your network and connection settings.");
}
void Controller::refreshUsage(bool userRequested) {
    if (m_request != Request::None || m_resetBusy) return;
    if (userRequested && m_mode == "remote" && m_status == ConnectionStatus::Offline) QHostInfo::clearCache();
    m_poll.stop();
    syncOfflineCountdown();
    if (m_mode == "local") {
        m_waitingForUsageRetry = false;
        if (!m_server.isAvailable() && m_status != ConnectionStatus::Offline) {
            m_status = ConnectionStatus::Connecting;
            m_message = QStringLiteral("Preparing the local usage server…");
            m_errorKind.clear();
        }
        emit changed();
        m_server.ensureAvailable();
        return;
    }
    if (backendUrl().isEmpty()) { m_status = ConnectionStatus::Setup; m_errorKind.clear(); emit changed(); return; }
    requestUsage();
}
void Controller::requestUsage() {
    if (m_request != Request::None || m_resetBusy) return;
    m_poll.stop();
    syncOfflineCountdown();
    if (m_mode == QStringLiteral("remote") && TlsProof::shouldUpgrade(QUrl(m_url), !m_token.isEmpty(),
        QDateTime::currentSecsSinceEpoch(), m_nextUpgradeAttempt)) { verifyRemote(true); return; }
    if (requiresHttpsUpgrade()) {
        fail(tr("Could not verify HTTPS. Check your access token, update the server or use SSH."), QStringLiteral("certificate"));
        return;
    }
    const auto url = Usage::endpoint(backendUrl());
    if (url.isEmpty()) { fail("Enter a valid HTTP or HTTPS backend address in settings."); return; }
    const ServerConnection transport = m_mode == QStringLiteral("local")
        ? m_server.connection() : ServerConnection{QUrl(backendUrl()), backendToken().toUtf8(), backendCertificate()};
    const auto request = backendRequest(url, transport);
    m_providerUsageWanted = false;
    startRequest(Request::Usage); log("Connection", "Requesting usage snapshot."); emit changed();
    auto reply = transportNetwork()->get(request); m_reply = reply;
    guardReply(reply, transport, m_mode == QStringLiteral("ssh") ? 27000 : 12000, 1024 * 1024);
    const quint64 generation = m_connectionGeneration;
    connect(reply, &QNetworkReply::finished, this, [this, reply, generation] {
        const int status = reply->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
        const bool redirected = reply->attribute(QNetworkRequest::RedirectionTargetAttribute).isValid();
        const auto error = reply->error(); const auto body = reply->isOpen() ? reply->readAll() : QByteArray();
        const bool certificateFailure = reply->property("headroomPinMismatch").toBool() || reply->property("headroomCertificateErrors").toBool();
        reply->deleteLater();
        if (generation != m_connectionGeneration) return;
        cancel();
        if (rejectRedirectOrToken(status, redirected)) return;
        if (status && status != 200) { fail(QString("Backend returned HTTP %1. Check the address and try again.").arg(status), "api"); return; }
        if (error != QNetworkReply::NoError) { reportNetworkFailure(certificateFailure); return; }
        QVariantList providers;
        if (body.size() > 1024 * 1024 || !Usage::parse(body, providers)) { fail("The backend returned an unexpected usage response.", "malformed"); return; }
        if (!m_verifiedProviderGeneration || m_status != ConnectionStatus::Ready)
            m_providerDirectoryWanted = true;
        m_verifiedProviderGeneration = generation;
        acceptSnapshot(providers);
        m_proofAttempted = false;
        fetchWantedProviderDirectory();
        if (m_providerUsageWanted) requestUsage();
    });
}
void Controller::recordProviderDiagnostics(const QVariantList &providers) {
    const auto safeTime = [](const QVariant &value) {
        const QString text = value.toString();
        if (text.size() > 64) return QString();
        const auto time = QDateTime::fromString(text, Qt::ISODateWithMs);
        return time.isValid() ? time.toUTC().toString(Qt::ISODateWithMs) : QString();
    };
    for (const auto &value : providers) {
        const auto provider = value.toMap();
        const QString name = provider["provider_name"].toString();
        const QString type = Usage::providerType(provider);
        if (!QStringList{"Claude", "Codex", "Cursor", "Grok", "OpenCodeGo", "MuseCode", "Antigravity", "Muse"}.contains(type)) continue;
        const auto status = provider["fetch_status"].toMap();
        const QString fetched = safeTime(status["fetched_at"]);
        if (fetched.isEmpty() || m_diagnosticAttempts.value(name) == fetched) continue;
        m_diagnosticAttempts.insert(name, fetched);
        const auto account = provider["account"].toMap();
        // Account labels are user text; diagnostics name the account by its config id only.
        const QString label = Usage::displayName(type) + (account.isEmpty() ? QString() : ":" + account["id"].toString());
        QStringList parts{QString("%1: fetched %2").arg(label, fetched),
            provider["is_success"].toBool() ? QStringLiteral("usage ok") : QStringLiteral("usage failed")};
        const QString kind = status["failure_kind"].toString();
        if (QStringList{"transient", "rate_limited", "auth", "other"}.contains(kind)) parts.append("failure " + kind);
        const auto d = status["diagnostics"].toMap();
        const QString operation = d["operation"].toString();
        if (QStringList{"usage", "reset_status", "profile"}.contains(operation)) parts.append("request " + operation);
        const double code = d["http_status"].toDouble();
        if (std::isfinite(code) && code >= 100 && code <= 599 && std::floor(code) == code) parts.append(QString("HTTP %1").arg(int(code)));
        for (const auto &field : {"retry_after", "next_attempt_at", "cooldown_until"}) {
            const QString time = safeTime(d[field]);
            if (!time.isEmpty()) parts.append(QString::fromLatin1(field) + " " + time);
        }
        const QString source = d["cooldown_source"].toString();
        if (QStringList{"retry_after", "backoff"}.contains(source)) parts.append("cooldown source " + source);
        log("Provider", parts.join("; "));
    }
}

void Controller::acceptSnapshot(const QVariantList &providers) {
    recordProviderDiagnostics(providers);
    ++m_snapshotSerial;
    m_backendOutage = false;
    retainReadings(providers, true);
    const qint64 now = QDateTime::currentSecsSinceEpoch();
    QSet<QString> transient;
    int failed = 0;
    for (const auto &value : providers) {
        const auto provider = value.toMap();
        if (provider["is_success"].toBool()) continue;
        ++failed;
        if (provider["fetch_status"].toMap()["failure_kind"].toString() != QStringLiteral("transient")) continue;
        const QString name = provider["provider_name"].toString();
        transient.insert(name);
        if (!m_transientSince.contains(name)) m_transientSince.insert(name, now);
    }
    for (auto it = m_transientSince.begin(); it != m_transientSince.end();) {
        if (transient.contains(it.key())) ++it; else it = m_transientSince.erase(it);
    }
    m_providers = providers; m_maskedProviders.clear(); m_lastGood = now; m_status = ConnectionStatus::Ready; m_message.clear();
    m_lookSnapshotGeneration = m_connectionGeneration;
    resetRetry();
    m_waitingForUsageRetry = false;
    log("Connection", QString("Snapshot received: %1 providers, %2 unavailable.").arg(providers.size()).arg(failed));
    restoreSignedInProviders();
    // An accepted refresh never counts as fresh data by itself; only a snapshot
    // whose every attempt time advanced proves the server finished the round.
    if (m_recovery.isActive() && refreshObserved(providers)) endRefreshWindow();
    observeResetUsage();
    const auto pinned = m_settingsService.value().pinnedHiddenProviders;
    QSet<QString> muted;
    for (const auto &value : m_providers) {
        const auto provider = value.toMap();
        const QString name = provider["provider_name"].toString();
        const bool canNotify = !pinned.contains(Usage::rowKey(provider));
        if (provider.contains("usage_events")) {
            m_notificationCenter.observeServerEvents(provider, m_notifications && canNotify, m_settingsService.value().unusedReminders);
            continue;
        }
        if (!canNotify) muted.insert(name);
        const QString type = Usage::providerType(provider);
        if ((type != "Codex" && type != "Claude") || !provider["is_success"].toBool()) continue;
        const auto credits = provider["rate_limit_reset_credits"].toMap();
        if (credits.contains("available_count"))
            m_notificationCenter.observeBankedResetCount(name, credits["available_count"].toLongLong(),
                credits["account_fingerprint"].toString(), m_notifications && canNotify);
    }
    for (const auto &value : m_providers) {
        const auto provider = value.toMap();
        const QString name = provider["provider_name"].toString();
        if (name != "Codex" && name != "Claude") continue;
        const auto automation = provider["reset_automation"];
        if (!automation.isValid() || automation.isNull()) continue;
        m_notificationCenter.observeAutomaticReset(name,
            automation.toMap()["last_event"].toMap(), m_notifications);
    }
    // Reminders run after the banked-count observe, which can clear that
    // counter's events, and before early-reset detection, which a restored
    // session supersedes.
    const auto restored = updateMeterStates();
    m_notificationCenter.observeUsage(m_providers, m_notifications, QDateTime::currentDateTimeUtc(), restored, muted);
    const bool creditsChanged = m_creditTracker.observeProviders(m_providers, creditConnectionScope());
    if (m_creditTracker.error() != m_creditTrackerError) {
        m_creditTrackerError = m_creditTracker.error();
        if (!m_creditTrackerError.isEmpty()) log(QStringLiteral("Credits"), m_creditTrackerError);
    }
    emit providersChanged(); emit settingsChanged(); emit changed();
    if (creditsChanged) emit creditDeltasChanged();
    m_credentials.consider(m_providers);
}
Controller::~Controller() {
    // The network manager outlives every other member, so an in-flight reply must be
    // disconnected and aborted before the members its handler touches are destroyed.
    cancel();
    cancelProviderRequest();
    cancelLook();
    cancelResetRequest();
    cancelAutomationRequest();
}
QString Controller::saveSettings(const QVariantMap &patch) {
    if (m_resetBusy) return "Wait for the reset request to finish before changing connections.";
    static const QHash<QString, int> types{{"mode", QMetaType::QString}, {"url", QMetaType::QString},
        {"token", QMetaType::QString}, {"sshUrl", QMetaType::QString}, {"trayProvider", QMetaType::QString},
        {"interval", QMetaType::Int}, {"notifications", QMetaType::Bool}, {"forgetToken", QMetaType::Bool},
        {"shareBrowserSignIns", QMetaType::Bool}, {"unusedReminders", QMetaType::Bool}, {"showRemaining", QMetaType::Bool}};
    for (auto it = patch.cbegin(); it != patch.cend(); ++it) {
        const int type = types.value(it.key(), QMetaType::UnknownType), actual = it->typeId();
        // QML numbers may arrive as doubles; only whole numbers are intervals.
        const bool valid = type == QMetaType::Int
            ? (actual == QMetaType::Int || actual == QMetaType::LongLong || actual == QMetaType::Double)
                && std::isfinite(it->toDouble()) && std::floor(it->toDouble()) == it->toDouble()
            : actual == type;
        if (type == QMetaType::UnknownType || !valid) return QStringLiteral("Unsupported setting: %1.").arg(it.key());
    }
    DesktopSettings updated = m_settingsService.value();
    const bool previousShareBrowser = updated.shareBrowserSignIns;
    const QString mode = patch.value("mode", m_mode).toString();
    QString url = patch.value("url", m_url).toString().trimmed();
    QString token = patch.value("token").toString().trimmed();
    const QString sshUrl = patch.value("sshUrl", m_sshUrl).toString().trimmed();
    const double interval = patch.value("interval", m_interval).toDouble();
    const bool notifications = patch.value("notifications", m_notifications).toBool();
    const bool forgetToken = patch.value("forgetToken", false).toBool();
    updated.shareBrowserSignIns = patch.value("shareBrowserSignIns", updated.shareBrowserSignIns).toBool();
    updated.unusedReminders = patch.value("unusedReminders", updated.unusedReminders).toBool();
    updated.showRemaining = patch.value("showRemaining", updated.showRemaining).toBool();
    updated.trayProvider = patch.value("trayProvider", updated.trayProvider).toString();
    if (mode != "local" && mode != "remote" && mode != "ssh") return "Choose a Local, HTTP(S), or SSH connection.";
    if (!SettingsService::validTrayProvider(updated.trayProvider)) return "Choose which provider the tray shows.";
    if (mode == QStringLiteral("ssh")) { url = m_url; token = m_token; }
    if (mode == "local") url = Usage::endpoint(m_url).isEmpty() ? QString() : m_url;
    if (mode == "remote" && Usage::endpoint(url).isEmpty()) return "Use an HTTP or HTTPS address without credentials, a query, or a fragment.";
    if (mode == "ssh" && !SshTransport::parseAddress(sshUrl)) return "Use ssh://[user@]host[:port] without a password, path, query, or fragment.";
    if (token.contains('\n') || token.contains('\r')) return "The bearer token must be a single line.";
    if (interval < 15 || interval > 900) return "Choose a refresh interval between 15 and 900 seconds.";
    const QString savedToken = forgetToken && mode == "remote" ? QString()
        : (token.isEmpty() && (mode != "remote" || url == m_url) ? m_token : token);
    const QString retainedSshUrl = sshUrl.isEmpty() && mode != "ssh" ? m_sshUrl : sshUrl;
    const bool connectionChanged = m_mode != mode || m_url != url || m_token != savedToken || m_sshUrl != retainedSshUrl;
    updated.connectionMode = mode; updated.url = url; updated.token = savedToken; updated.sshUrl = retainedSshUrl;
    updated.interval = int(interval); updated.notifications = notifications; updated.order = m_order;
    const QString error = m_settingsService.save(updated, true);
    if (!error.isEmpty()) return error;
    m_resetConfirmation.clear();
    if (!connectionChanged && m_status == ConnectionStatus::Ready) {
        const bool intervalChanged = m_interval != int(interval);
        m_interval = int(interval);
        m_notifications = notifications;
        updateTrayProvider();
        syncConnection();
        if (intervalChanged && m_startPolling && m_request == Request::None) {
            const int seconds = transientRecoveryActive() ? qMin(m_interval, 15) : m_interval;
            m_poll.start(seconds * 1000);
        }
        log("Settings", "Settings saved.");
        emit settingsChanged();
        emit changed();
        if (updated.shareBrowserSignIns && !previousShareBrowser) m_credentials.consider(m_providers);
        return {};
    }
    if (mode == "remote") QHostInfo::clearCache();
    cancel();
    if (connectionChanged) { m_proofAttempted = false; m_nextUpgradeAttempt = 0; invalidateConnection(); }
    m_network.clearConnectionCache();
    m_waitingForUsageRetry = false;
    if (connectionChanged) {
        m_providers.clear();
        m_maskedProviders.clear();
        m_lastGood = 0;
        m_warningStates.clear();
        m_notificationCenter.clearEventCursors();
        m_concerns.clear();
        m_notificationCenter.resetBankedResetBaseline();
        m_notificationCenter.resetUsageBaseline();
        m_notificationCenter.resetAutomaticResetBaseline();
        cancelAutomationRequest();
    }
    m_mode = mode; m_url = url; m_token = savedToken; m_sshUrl = retainedSshUrl; m_interval = int(interval); m_notifications = notifications;
    updateTrayProvider();
    m_server.configure(m_mode, m_token);
    syncConnection();
    m_status = ConnectionStatus::Connecting; m_message.clear(); resetRetry();
    log("Settings", "Connection settings saved.");
    emit settingsChanged(); emit providersChanged(); emit changed(); refresh(); return {};
}
QVariantList Controller::providers() const {
    auto result = m_providers;
    const auto rank = [&](const QVariant &v) -> double {
        const auto row = v.toMap();
        const auto i = m_order.indexOf(Usage::rowKey(row));
        if (i >= 0) return i;
        const auto typeIndex = m_order.indexOf(Usage::providerType(row));
        return typeIndex < 0 ? 999 : typeIndex + 0.5;
    };
    std::stable_sort(result.begin(), result.end(), [&](const QVariant &a, const QVariant &b) {
        return rank(a) < rank(b);
    });
    return result;
}

QVariantList Controller::visibleProviders() const {
    QVariantList result;
    const auto &settings = m_settingsService.value();
    for (const auto &value : providers()) {
        const auto row = value.toMap();
        const QString key = Usage::rowKey(row);
        if (Usage::isAbsent(row) || settings.hiddenProviders.contains(key) || settings.pinnedHiddenProviders.contains(key)) continue;
        result.append(value);
    }
    return result;
}

QVariantList Controller::hiddenWithoutRow() const {
    QVariantList result;
    const auto &settings = m_settingsService.value();
    if (settings.hiddenProviders.isEmpty() && settings.pinnedHiddenProviders.isEmpty()) return result;
    QSet<QString> seenKeys;
    for (const auto &value : m_providers)
        seenKeys.insert(Usage::rowKey(value.toMap()));
    for (const auto &entry : m_providerDirectory) seenKeys.insert(entry.name);
    for (const auto &key : settings.hiddenProviders + settings.pinnedHiddenProviders) {
        if (seenKeys.contains(key)) continue;
        seenKeys.insert(key);
        const auto separator = key.indexOf(':');
        const QString label = separator < 0 ? Usage::displayName(key)
            : Usage::displayName(key.left(separator)) + " (" + key.mid(separator + 1) + ")";
        result.append(QVariantMap{{"row_key", key}, {"display_name", label}, {"hide_mode", ProviderDirectory::hideMode(settings, key)}});
    }
    return result;
}
QString Controller::primary() const {
    if (!m_providers.isEmpty()) {
        // The tray and footer only ever name a card the dashboard actually shows.
        const auto visible = visibleProviders();
        return visible.isEmpty() ? QString() : visible.first().toMap()["provider_name"].toString();
    }
    // Without rows an account key ("Claude:work") has no label; the tray shows its provider type.
    const auto &settings = m_settingsService.value();
    for (const auto &key : m_order) {
        const QString type = key.section(':', 0, 0);
        if (!settings.hiddenProviders.contains(key) && !settings.pinnedHiddenProviders.contains(key)
            && !settings.pinnedHiddenProviders.contains(type)) return type;
    }
    return {};
}

bool Controller::hideProvider(const QString &name) {
    for (const auto &value : m_providers) {
        const auto row = value.toMap();
        if (row["provider_name"].toString() != name) continue;
        if (Usage::isAbsent(row)) return false;
        const QString state = row.value("auth").toMap().value("state").toString();
        const bool untilSignIn = ProviderDirectory::needsSignIn(state);
        const QString key = Usage::rowKey(row);
        const auto &settings = m_settingsService.value();
        if (settings.hiddenProviders.contains(key) || settings.pinnedHiddenProviders.contains(key)) return true;
        auto hidden = untilSignIn ? settings.hiddenProviders : settings.pinnedHiddenProviders;
        if (hidden.size() >= 64) return false;
        hidden.append(key);
        const QString error = untilSignIn ? m_settingsService.saveHiddenProviders(hidden)
            : m_settingsService.savePinnedHiddenProviders(hidden);
        if (!error.isEmpty()) {
            log(QStringLiteral("Settings"), QStringLiteral("Could not save the hidden card: ") + error);
            return false;
        }
        log(QStringLiteral("Settings"), diagnosticRowName(row) + (untilSignIn
            ? QStringLiteral(" card hidden until sign-in.") : QStringLiteral(" card hidden until shown from Settings.")));
        // Never leave the tray pointing at a card the user just hid, even offline.
        if (m_tray.key == key) m_tray = {};
        updateTrayProvider();
        m_notificationCenter.post("providerVisibility_" + key, Usage::displayName(name) + " hidden",
            untilSignIn ? "It comes back when you sign in again. You can show it from Settings."
                : "Its usage alerts and reminders are off. You can show it from Settings.");
        emit settingsChanged(); emit providersChanged(); emit changed();
        return true;
    }
    return false;
}

bool Controller::showProvider(const QString &rowKey) {
    auto settings = m_settingsService.value();
    const auto untilSignIn = settings.hiddenProviders.removeAll(rowKey);
    const auto pinned = settings.pinnedHiddenProviders.removeAll(rowKey);
    if (!untilSignIn && !pinned) return true;
    const QString error = m_settingsService.save(settings);
    if (!error.isEmpty()) {
        log(QStringLiteral("Settings"), QStringLiteral("Could not show the hidden card: ") + error);
        return false;
    }
    log(QStringLiteral("Settings"), QStringLiteral("A hidden card was shown from Settings."));
    updateTrayProvider();
    emit settingsChanged(); emit providersChanged(); emit changed();
    return true;
}

bool Controller::restoreSignedInProviders() {
    auto hidden = m_settingsService.value().hiddenProviders;
    if (hidden.isEmpty()) return false;
    QStringList restored;
    for (const auto &value : m_providers) {
        const auto row = value.toMap();
        const QString key = Usage::rowKey(row);
        if (!hidden.contains(key)) continue;
        if (row.value("auth").toMap().value("state").toString() != QStringLiteral("signed_in")) continue;
        hidden.removeAll(key);
        restored.append(diagnosticRowName(row));
    }
    if (restored.isEmpty()) return false;
    const QString error = m_settingsService.saveHiddenProviders(hidden);
    if (!error.isEmpty()) {
        log(QStringLiteral("Settings"), QStringLiteral("Could not save the provider visibility change: ") + error);
        return false;
    }
    for (const auto &name : restored)
        log(QStringLiteral("Settings"), name + QStringLiteral(" is signed in again; its card is shown."));
    return true;
}
void Controller::moveProvider(const QString &source, const QString &target, bool after) {
    if (source == target) return;
    QStringList order;
    QString sourceKey, targetKey;
    for (const auto &p : providers()) {
        const auto row = p.toMap();
        const auto name = row["provider_name"].toString();
        const auto key = Usage::rowKey(row);
        order.append(key);
        if (name == source) sourceKey = key;
        if (name == target) targetKey = key;
    }
    if (sourceKey.isEmpty() || targetKey.isEmpty()) return;
    order.removeAll(sourceKey); order.insert(order.indexOf(targetKey) + (after ? 1 : 0), sourceKey);
    for (const auto &name : m_order) if (!order.contains(name)) order.append(name);
    const auto previous = m_order; m_order = order;
    const QString error = m_settingsService.saveOrder(order, order.first());
    if (!error.isEmpty()) {
        m_order = previous;
        m_notificationCenter.post("providerCard_" + source, "Order could not be saved", error, 2);
        return;
    }
    log("Settings", "Provider order changed.");
    emit settingsChanged(); emit providersChanged(); emit changed();
}

QString Controller::providerTypeFor(const QString &name) const {
    // Outage-masked rows retain identity fields in m_providers; retained readings
    // contain only meters and do not provide a separate row identity.
    for (const auto &value : m_providers) {
        const auto row = value.toMap();
        if (row["provider_name"].toString() == name) return Usage::providerType(row);
    }
    return name;
}

QVariantMap Controller::concern(const QString &provider, const QVariantMap &bucket) const {
    if (!Usage::isPercent(bucket)) return Usage::concern(providerTypeFor(provider), bucket);
    return m_concerns.value(qMakePair(provider, bucket["id"].toString()));
}
bool Controller::isPercent(const QVariantMap &bucket) const { return Usage::isPercent(bucket); }
QStringList Controller::detailRows(const QVariantMap &provider) const { return Usage::detailRows(provider); }
QStringList Controller::detailSummary(const QVariantMap &provider) const { return Usage::detailSummary(provider); }
QVariantMap Controller::creditInfo(const QVariantMap &provider) const { return Usage::creditInfo(provider); }
QVariantMap Controller::claimCreditDelta(const QString &provider) {
    if (m_captureMode) return {};
    return m_creditTracker.claimDelta(provider);
}
QVariantMap Controller::pendingCreditDelta(const QString &provider) const {
    return m_creditTracker.pendingDelta(provider);
}
QString Controller::creditConnectionScope() const {
    if (m_mode == QStringLiteral("local")) return QStringLiteral("local");
    if (m_mode == QStringLiteral("ssh")) return QStringLiteral("ssh:") + m_sshUrl.trimmed();
    const QUrl parsed(m_url.trimmed());
    if (!parsed.isValid() || parsed.host().isEmpty()) return QStringLiteral("remote:") + m_url.trimmed();
    return QStringLiteral("remote:%1:%2%3").arg(parsed.host().toLower()).arg(parsed.port()).arg(parsed.path());
}
QString Controller::warningColor(int severity) const { return Usage::warningColor(Usage::WarningLevel(qBound(0, severity, 3))); }
QSet<QString> Controller::updateMeterStates() {
    // Don't infer recovery from old usage readings during a connection outage.
    if (m_status != ConnectionStatus::Ready) return {};
    struct Alert { QString target, title, message; int severity; };
    QList<Alert> alerts;
    const auto now = QDateTime::currentDateTimeUtc();
    QSet<MeterKey> present;
    QSet<QString> failedProviders;
    const auto &settings = m_settingsService.value();
    const auto pinned = settings.pinnedHiddenProviders;
    for (const auto &value : m_providers) {
        const auto provider = value.toMap();
        const auto name = provider["provider_name"].toString();
        if (!provider["is_success"].toBool()) { failedProviders.insert(name); continue; }
        const bool notify = !provider.contains("usage_events") && m_notifications && !pinned.contains(Usage::rowKey(provider));
        for (const auto &item : provider["buckets"].toList()) {
            const auto bucket = item.toMap();
            const MeterKey key(name, bucket["id"].toString());
            if (!Usage::isPercent(bucket)) {
                m_warningStates.remove(key); m_concerns.remove(key);
                continue;
            }
            present.insert(key);
            auto assessment = Usage::concern(Usage::providerType(provider), bucket, now);
            const auto reset = QDateTime::fromString(bucket["resets_at"].toString(), Qt::ISODateWithMs);
            const auto window = reset.isValid() ? QString::number(reset.toMSecsSinceEpoch()) : QString();
            // Once a known window expires, wait for its replacement. Reusing
            // cached usage with percentage-only fallback would create false alerts.
            const auto prior = m_warningStates.constFind(key);
            if (reset.isValid() && reset <= now && prior != m_warningStates.cend()
                && prior->initialized && prior->window == window) {
                auto retained = m_concerns.value(key);
                retained["available"] = false;
                retained["detail"] = "The reset time has passed. Waiting for the backend's replacement window.\nState: "
                    + Usage::warningName(prior->level) + ". The previous warning state is retained until fresh window data arrives.";
                retained["remainingDetail"] = retained["detail"];
                m_concerns.insert(key, retained);
                continue;
            }
            auto &state = m_warningStates[key];
            Usage::WarningTransition transition;
            if (bucket.contains("warning_level")) {
                const auto level = Usage::WarningLevel(bucket["warning_level"].toInt());
                transition = {state.level, level, state.level != level, false, state.window != window};
                state = {level, window, true};
            } else {
                transition = Usage::advanceWarning(state, bucket["utilization"].toDouble(),
                    assessment["available"].toBool(), assessment["pressure"].toDouble(), window);
            }
            assessment["severity"] = int(transition.to);
            assessment["level"] = Usage::warningName(transition.to);
            assessment["color"] = Usage::warningColor(transition.to);
            for (const auto &detail : {QStringLiteral("detail"), QStringLiteral("remainingDetail")})
                assessment[detail] = assessment[detail].toString() + "\nState: " + Usage::warningName(transition.to)
                    + ". Lower recovery thresholds prevent repeated alerts near a boundary.";
            m_concerns.insert(key, assessment);
            if (transition.changed)
                log("Warning", "Meter transitioned from " + Usage::warningName(transition.from) + " to " + Usage::warningName(transition.to) + ".");
            if (transition.notify && notify) {
                const QString title = Usage::displayName(name) + " · " + bucket["label"].toString()
                    + " · " + Usage::warningName(transition.to);
                const QString message = QString("%1: %2% used, %3% remaining. %4")
                    .arg(bucket["label"].toString()).arg(bucket["utilization"].toDouble(), 0, 'f', 1)
                    .arg(assessment["remaining"].toDouble(), 0, 'f', 1)
                    .arg(assessment["available"].toBool() ? QString("%1% of the remaining allowance was spent ahead of pace.").arg(assessment["pressure"].toDouble() * 100, 0, 'f', 0) : QString("Pacing unavailable."));
                alerts.append({"meter_" + name + "_" + bucket["id"].toString(), title, message, int(transition.to)});
            }
        }
    }
    for (const auto &key : m_warningStates.keys()) {
        if (!present.contains(key) && !failedProviders.contains(key.first)) {
            m_warningStates.remove(key); m_concerns.remove(key);
        }
    }
    updateTrayProvider();
    // Reminders are recorded before anything is shown, so a restart never repeats them.
    const auto reminders = m_reminders.evaluate(m_providers, now, m_notifications, settings.unusedReminders, pinned);
    if (m_reminders.error() != m_reminderError) {
        m_reminderError = m_reminders.error();
        if (!m_reminderError.isEmpty()) log(QStringLiteral("Notifications"), m_reminderError);
    }
    // A depleted session says more than the same meter's Critical alert.
    QSet<QString> depleted, restored;
    for (const auto &reminder : reminders) {
        if (reminder.kind == Reminder::Kind::SessionDepleted) depleted.insert(reminder.target);
        if (reminder.kind == Reminder::Kind::SessionRestored) restored.insert(reminder.target);
    }
    for (const auto &alert : alerts)
        if (!depleted.contains(alert.target)) m_notificationCenter.post(alert.target, alert.title, alert.message, alert.severity);
    for (const auto &reminder : reminders)
        m_notificationCenter.post(reminder.target, reminder.title, reminder.message, reminder.severity);
    return restored;
}
void Controller::updateTrayProvider() {
    if (m_settingsService.value().trayProvider != QStringLiteral("constrained")) { m_tray = {}; return; }
    // Masked rows during an outage carry no readings; keep the selection until
    // the server answers again, like the warning tiers.
    if (m_status != ConnectionStatus::Ready) return;
    m_tray = TrayVisual::constrainedProvider(visibleProviders(), m_tray.key,
        [this](const QString &provider, const QVariantMap &bucket) { return concern(provider, bucket); });
}
QString Controller::trayProvider() const {
    if (!m_tray.key.isEmpty()) {
        for (const auto &value : m_providers) {
            const auto row = value.toMap();
            if (Usage::rowKey(row) == m_tray.key) return row["provider_name"].toString();
        }
    }
    return primary();
}
QString Controller::trayMeter() const {
    if (m_tray.key.isEmpty()) return {};
    for (const auto &value : m_providers)
        if (Usage::rowKey(value.toMap()) == m_tray.key) return m_tray.meter;
    return {};
}
QVariantList Controller::notches(const QString &provider, const QVariantMap &bucket) const { return Usage::notches(providerTypeFor(provider), bucket); }
QVariantMap Controller::pacing(const QString &provider, const QVariantMap &bucket) const { return Usage::pacing(providerTypeFor(provider), bucket); }
QString Controller::countdown(const QString &timestamp) const { return Usage::countdown(timestamp); }
QString Controller::resetTimeLabel(const QString &timestamp) const { return Usage::resetTimeLabel(timestamp); }
void Controller::setPrimary(const QString &name) {
    moveProvider(name, primary(), false);
}
void Controller::setShowRemaining(bool enabled) {
    if (enabled == showRemaining()) return;
    const QString error = m_settingsService.saveShowRemaining(enabled);
    if (!error.isEmpty()) {
        m_notificationCenter.post("providerCard_" + primary(), "Usage display could not be saved", error, 2);
        return;
    }
    emit settingsChanged();
}
QString Controller::saveStartupPreference(bool enabled) {
    const QString error = m_settingsService.saveStartupPreference(enabled);
    if (error.isEmpty()) emit settingsChanged();
    return error;
}
QString Controller::completeStartupMigration() {
    const QString error = m_settingsService.completeStartupMigration();
    if (error.isEmpty()) emit settingsChanged();
    return error;
}
void Controller::copyText(const QString &text) { QGuiApplication::clipboard()->setText(text); }
