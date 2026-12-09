#include "controller.h"
#include "usage.h"
#include <QJsonDocument>
#include <algorithm>

namespace {
constexpr qint64 maximumDirectoryBytes = 32 * 1024;

bool platformIsThisComputer(const QString &platform) {
#if defined(Q_OS_WIN)
    return platform.startsWith(QStringLiteral("windows_"));
#elif defined(Q_OS_MACOS)
    return platform.startsWith(QStringLiteral("darwin_"));
#elif defined(Q_OS_LINUX)
    return platform.startsWith(QStringLiteral("linux_"));
#else
    Q_UNUSED(platform);
    return false;
#endif
}

QString cliBusyNote() { return QStringLiteral("Another agy installation is running. Try again when it finishes."); }

QString replyNote(const QString &code, const QString &name, bool ownsServer) {
    if (code == "restart_required") return ownsServer
        ? QStringLiteral("Quit and reopen Headroom, then turn it on.")
        : QStringLiteral("The server's config changed since it started. Restart the server, then turn it on.");
    if (code == "automatic_reset_armed")
        return QStringLiteral("Cancel the automatic reset on the %1 card first.").arg(name);
    if (code == "automatic_reset_unverified")
        return QStringLiteral("The server couldn't check for an armed automatic reset. Try again.");
    if (code == "config_busy")
        return QStringLiteral("The server's config is being changed by something else. Try again.");
    if (code == "provider_unavailable")
        return QStringLiteral("The server couldn't start this provider.");
    if (code == "config_unsupported" || code == "config_invalid")
        return QStringLiteral("The server can't edit this config. Check the config on the server, then try again.");
    return QStringLiteral("The server couldn't change this provider. Try again.");
}
}

QString Controller::providersCapability() const {
    switch (m_providerCapability) {
    case ProviderCapability::Unknown: return QStringLiteral("unknown");
    case ProviderCapability::Supported: return QStringLiteral("supported");
    case ProviderCapability::Unsupported: return QStringLiteral("unsupported");
    case ProviderCapability::Insecure: return QStringLiteral("insecure");
    case ProviderCapability::Unavailable: return QStringLiteral("unavailable");
    }
    Q_UNREACHABLE();
}

QString Controller::providersHint() const {
    switch (m_providerCapability) {
    case ProviderCapability::Unknown:
    case ProviderCapability::Supported: return {};
    case ProviderCapability::Unsupported: return QStringLiteral("Update the server to turn providers on or off here.");
    case ProviderCapability::Insecure: return QStringLiteral("Turning providers on or off needs an encrypted connection. Update the server to turn on HTTPS, or connect with SSH.");
    case ProviderCapability::Unavailable: return QStringLiteral("Provider settings couldn't be loaded from this server.");
    }
    Q_UNREACHABLE();
}

QVariantList Controller::providerStatus() const {
    auto entries = ProviderDirectory::merge(m_providerDirectory, {m_providers, m_settingsService.value(),
        [this](const QVariantMap &row) { return loginCopy(row); }});
    for (auto &value : entries) {
        auto entry = value.toMap();
        const auto id = entry.value("id").toString();
        for (const auto *key : {"cli_step", "cli_note", "cli_command", "cli_consent"}) entry[key] = QString();
        if (id.isEmpty()) { value = entry; continue; }
        const auto directoryEntry = std::find_if(m_providerDirectory.cbegin(), m_providerDirectory.cend(),
            [&](const auto &candidate) { return candidate.id == id; });
        if (directoryEntry != m_providerDirectory.cend()) entry.insert(providerCliRow(*directoryEntry));
        entry["can_toggle"] = entry.value("can_toggle").toBool() && m_providerCapability == ProviderCapability::Supported
            && m_providerBusyId.isEmpty() && !m_captureMode;
        entry["busy"] = id == m_providerBusyId;
        entry["error"] = m_providerErrors.value(id);
        if (m_providerNotes.contains(id)) entry["toggle_note"] = m_providerNotes.value(id);
        value = entry;
    }
    return entries;
}

void Controller::cancelProviderRequest() {
    if (!m_providerReply) return;
    disconnect(m_providerReply, nullptr, this, nullptr);
    m_providerReply->abort();
    m_providerReply->deleteLater();
    m_providerReply.clear();
}

void Controller::clearProviderDirectory() {
    cancelProviderRequest();
    m_providerCapability = ProviderCapability::Unknown;
    m_verifiedProviderGeneration.reset();
    m_providerDirectory.clear();
    m_providerBusyId.clear();
    m_providerNotes.clear();
    m_providerErrors.clear();
    m_providerUsageWanted = false;
    m_cliConsent.reset();
    m_cliAwaitingDirectory.clear();
    m_cliRefreshOwed = false;
    m_cliUnseen.clear();
    m_providerCliNotes.clear();
    // A helper still running for the previous connection runs out unseen and is dismissed when it ends.
    m_cliInstallId.clear();
    if (m_toolInstaller && !m_toolInstaller->running()) m_toolInstaller->dismiss();
    emit providerCliInstallChanged();
}

std::optional<ServerConnection> Controller::verifiedProviderTransport() const {
    if (m_captureMode || m_resetBusy || m_status != ConnectionStatus::Ready
        || m_verifiedProviderGeneration != m_connectionGeneration || remoteVerificationPending()) return std::nullopt;
    const auto transport = m_mode == "local" ? m_server.connection()
        : ServerConnection{QUrl(backendUrl()), backendToken().toUtf8(), backendCertificate()};
    const auto scheme = transport.url.scheme();
    if (m_mode == "ssh" && scheme == "ssh") return transport;
    if ((m_mode == "local" || m_mode == "remote") &&
        (scheme == "https" || (scheme == "http" && transport.token.isEmpty()))) return transport;
    return std::nullopt;
}

void Controller::requestProviderDirectory() {
    if (m_captureMode) return;
    if (!m_providerErrors.isEmpty()) {
        m_providerErrors.clear();
        emit providerDirectoryChanged();
    }
    // Requests for the read already in progress coalesce; a toggle owns its
    // own refresh when it finishes.
    if (m_providerReply && m_providerBusyId.isEmpty()) return;
    m_providerDirectoryWanted = true;
    fetchWantedProviderDirectory();
}

void Controller::fetchWantedProviderDirectory() {
    if (!m_providerDirectoryWanted || m_providerReply || m_captureMode) return;
    if (const auto transport = verifiedProviderTransport()) {
        m_providerDirectoryWanted = false;
        sendProviderRequest(*transport, {}, {});
    } else if (m_mode == "remote" && QUrl(m_url).scheme() == "http" && !m_token.isEmpty()
               && !remoteVerificationPending() && m_providerCapability != ProviderCapability::Insecure) {
        m_providerCapability = ProviderCapability::Insecure;
        emit providerDirectoryChanged();
    }
}

QString Controller::setProviderEnabled(const QString &id, bool enabled, const QString &termsId) {
    if (m_captureMode) return {};
    auto entry = std::find_if(m_providerDirectory.begin(), m_providerDirectory.end(), [&](const auto &candidate) {
        return candidate.id == id;
    });
    const auto reject = [&](const QString &message) {
        if (entry != m_providerDirectory.end()) {
            m_providerErrors.insert(id, message);
            emit providerDirectoryChanged();
        }
        return message;
    };
    const auto transport = verifiedProviderTransport();
    if (m_resetBusy) return reject(QStringLiteral("Wait for the reset request to finish before changing providers."));
    if (!transport) return reject(providersHint().isEmpty()
        ? QStringLiteral("Wait for a verified server connection before changing providers.") : providersHint());
    if (m_providerCapability != ProviderCapability::Supported)
        return reject(providersHint().isEmpty() ? QStringLiteral("Wait for provider settings to load.") : providersHint());
    if (entry == m_providerDirectory.end()) return {};
    if (!m_providerBusyId.isEmpty()) return reject(QStringLiteral("Wait for the provider change to finish."));
    if (entry->lockedBy == "environment" || entry->enabled == enabled) return {};
    if (enabled && !entry->terms.isEmpty() && termsId != entry->terms.value("id").toString()) {
        emit providerTermsRequired(id, entry->terms);
        return {};
    }
    cancelProviderRequest();
    QJsonObject payload{{"enabled", enabled}};
    if (enabled && !entry->terms.isEmpty()) payload["terms_accepted"] = termsId;
    m_providerErrors.remove(id);
    m_providerNotes.remove(id);
    m_providerBusyId = id;
    sendProviderRequest(*transport, id, QJsonDocument(payload).toJson(QJsonDocument::Compact));
    emit providerDirectoryChanged();
    return {};
}

void Controller::sendProviderRequest(const ServerConnection &transport, const QString &id, const QByteArray &body) {
    auto url = Usage::endpoint(transport.url.toString());
    auto path = url.path();
    path.chop(QStringLiteral("usage").size());
    url.setPath(path + (id.isEmpty() ? QStringLiteral("providers") : QStringLiteral("providers/%1/enabled").arg(id)));
    auto request = backendRequest(url, transport);
    if (!id.isEmpty()) request.setHeader(QNetworkRequest::ContentTypeHeader, "application/json");
    auto reply = id.isEmpty() ? transportNetwork()->get(request) : transportNetwork()->put(request, body);
    m_providerReply = reply;
    guardReply(reply, transport, m_mode == "ssh" ? 27000 : 12000, maximumDirectoryBytes);
    const auto generation = m_connectionGeneration;
    const quint64 directoryRead = id.isEmpty() ? ++m_providerDirectoryReads : 0;
    connect(reply, &QNetworkReply::finished, this, [this, reply, id, generation, directoryRead] {
        reply->deleteLater();
        if (generation != m_connectionGeneration) return;
        m_providerReply.clear();
        m_providerBusyId.clear();
        finishProviderRequest(reply, id, directoryRead);
    });
}

bool Controller::acceptProviderDirectory(const QJsonObject &reply) {
    const auto directory = ProviderDirectory::parse(reply);
    if (!directory) return false;
    m_providerDirectory = *directory;
    m_providerCapability = ProviderCapability::Supported;
    for (const auto &entry : m_providerDirectory)
        if (entry.cli.value("state").toString() != QStringLiteral("missing")) m_cliUnseen.remove(entry.id);
    dropInvalidCliConsent();
    return true;
}

bool Controller::cliConsentMatches(const CliConsent &consent) const {
    if (m_captureMode || !m_toolInstaller || consent.generation != m_connectionGeneration) return false;
    const auto entry = std::find_if(m_providerDirectory.cbegin(), m_providerDirectory.cend(),
        [&](const auto &candidate) { return candidate.id == consent.id; });
    return entry != m_providerDirectory.cend()
        && entry->cli.value("state").toString() == consent.state
        && entry->cli.value("platform").toString() == consent.platform
        && entry->cli.value("install_dir").toString() == consent.installDir
        && providerCliOffered(*entry);
}

void Controller::dropInvalidCliConsent() {
    if (m_cliConsent && !cliConsentMatches(*m_cliConsent)) {
        m_cliConsent.reset();
        emit providerCliInstallChanged();
    }
}

void Controller::providerCliGateChanged() {
    dropInvalidCliConsent();
    emit providerDirectoryChanged();
}

bool Controller::providerCliOffered(const ProviderDirectory::Entry &entry) const {
    const auto &cli = entry.cli;
    return m_mode == QStringLiteral("local") && (m_server.ownsProcess() || m_server.isAttached())
        && verifiedProviderTransport() && m_toolInstaller && m_toolInstaller->available()
        && entry.enabled && platformIsThisComputer(cli.value("platform").toString())
        && cli.value("installable").toBool() && !cli.value("install_dir").toString().isEmpty();
}

QVariantMap Controller::providerCliRow(const ProviderDirectory::Entry &entry) const {
    const auto &cli = entry.cli;
    const auto state = cli.value("state").toString();
    if (!entry.enabled || (state != QStringLiteral("missing") && state != QStringLiteral("managed"))) return {};
    const bool local = m_mode == QStringLiteral("local");
    // The bundled server runs here whatever platform it reports; an attached one may be in WSL.
    const bool here = local && (m_server.ownsProcess() || platformIsThisComputer(cli.value("platform").toString()));
    const bool offered = providerCliOffered(entry);
    const QString where = here ? QStringLiteral("on this computer")
        : local ? QStringLiteral("on the computer running the server") : QStringLiteral("on the server");
    QString step, note, command;
    if (state == QStringLiteral("missing")) {
        step = offered ? QStringLiteral("install") : QStringLiteral("guide");
        if (offered) note = QStringLiteral("agy isn't installed on this computer.");
        else if (here && !cli.value("installable").toBool())
            note = QStringLiteral("agy isn't installed on this computer. Google doesn't publish it for this computer, so Headroom can't install it.");
        else if (cli.value("has_install_command").toBool()) {
            note = QStringLiteral("agy isn't installed %1. To install Headroom's copy, run this %2")
                .arg(where, here ? QStringLiteral("in a terminal:") : QStringLiteral("there:"));
            command = ProviderDirectory::installCommand;
        } else note = QStringLiteral("agy isn't installed %1.").arg(where);
        if (m_cliUnseen.contains(entry.id))
            note = QStringLiteral("agy was installed on this computer, but this server doesn't see it. It may be running somewhere else.");
    } else {
        const auto version = cli.value("version").toString();
        const QString copy = version.isEmpty() ? QStringLiteral("Using Headroom's copy of agy")
            : QStringLiteral("Using Headroom's copy of agy %1").arg(version);
        if (offered) step = QStringLiteral("update");
        note = copy + (local ? QStringLiteral(".") : QStringLiteral(" on the server."));
    }
    if (m_providerCliNotes.contains(entry.id)) note = m_providerCliNotes.value(entry.id);
    const auto directory = cli.value("install_dir").toString();
    const QString rest = QStringLiteral("from storage.googleapis.com and keep a private copy in %1. "
        "Nothing else on this computer is changed, and agy is not added to your PATH.").arg(directory);
    const QString consent = step == QStringLiteral("install")
        ? QStringLiteral("Headroom can download Google's official Antigravity CLI (agy), about 320 MB, ") + rest
        : step == QStringLiteral("update")
        ? QStringLiteral("Headroom will check Google for a newer Antigravity CLI (agy) and download it, about 320 MB, ") + rest
        : QString();
    return {{"cli_step", step}, {"cli_note", note}, {"cli_command", command}, {"cli_consent", consent}};
}

void Controller::setToolInstaller(ToolInstallService *installer) {
    if (m_toolInstaller) disconnect(m_toolInstaller, nullptr, this, nullptr);
    m_toolInstaller = installer;
    if (installer) {
        connect(installer, &ToolInstallService::changed, this, &Controller::providerCliInstallChanged);
        connect(installer, &ToolInstallService::finished, this, &Controller::finishProviderCliInstall);
    }
    if (m_cliConsent && !cliConsentMatches(*m_cliConsent)) m_cliConsent.reset();
    emit providerDirectoryChanged();
    emit providerCliInstallChanged();
}

QVariantMap Controller::providerCliInstall() const {
    const bool bound = m_toolInstaller && !m_cliInstallId.isEmpty() && m_cliInstallGeneration == m_connectionGeneration;
    return {{"consent_id", m_cliConsent ? m_cliConsent->id : QString()},
        {"provider_id", bound ? m_cliInstallId : QString()},
        {"state", bound ? m_toolInstaller->state() : QStringLiteral("idle")},
        {"status_text", bound ? m_toolInstaller->statusText() : QString()},
        {"bytes_done", bound ? m_toolInstaller->bytesDone() : 0},
        {"bytes_total", bound ? m_toolInstaller->bytesTotal() : -1}};
}

void Controller::requestProviderCliInstall(const QString &id) {
    if (m_captureMode || !m_toolInstaller) return;
    const auto entry = std::find_if(m_providerDirectory.cbegin(), m_providerDirectory.cend(),
        [&](const auto &candidate) { return candidate.id == id; });
    if (entry == m_providerDirectory.cend()) return;
    if (m_toolInstaller->running()) {
        m_providerCliNotes.insert(id, cliBusyNote());
        emit providerDirectoryChanged();
        return;
    }
    const auto step = providerCliRow(*entry).value("cli_step").toString();
    if (step != QStringLiteral("install") && step != QStringLiteral("update")) return;
    if (m_providerCliNotes.remove(id)) emit providerDirectoryChanged();
    if (!m_cliInstallId.isEmpty()) { m_cliInstallId.clear(); m_toolInstaller->dismiss(); }
    m_cliConsent = CliConsent{id, entry->cli.value("state").toString(), entry->cli.value("platform").toString(),
        entry->cli.value("install_dir").toString(), m_connectionGeneration};
    emit providerCliInstallChanged();
}

void Controller::confirmProviderCliInstall() {
    if (!m_cliConsent) return;
    const auto consent = *m_cliConsent;
    m_cliConsent.reset();
    emit providerCliInstallChanged();
    if (!cliConsentMatches(consent)) return;
    if (m_toolInstaller->running()) {
        m_providerCliNotes.insert(consent.id, cliBusyNote());
        emit providerDirectoryChanged();
        return;
    }
    m_cliInstallId = consent.id;
    m_cliInstallGeneration = consent.generation;
    if (!m_toolInstaller->start(consent.id, consent.installDir)) m_cliInstallId.clear();
    emit providerCliInstallChanged();
}

void Controller::cancelProviderCliConsent() {
    if (!m_cliConsent) return;
    m_cliConsent.reset();
    emit providerCliInstallChanged();
}

void Controller::cancelProviderCliInstall() {
    if (m_toolInstaller && !m_cliInstallId.isEmpty() && m_cliInstallGeneration == m_connectionGeneration)
        m_toolInstaller->cancel();
}

void Controller::dismissProviderCliInstall() {
    if (!m_toolInstaller || m_cliInstallId.isEmpty() || m_toolInstaller->running()) return;
    m_cliInstallId.clear();
    m_toolInstaller->dismiss();
    emit providerCliInstallChanged();
}

void Controller::finishProviderCliInstall() {
    // Whichever connection started it, the installation that made a row busy has ended.
    if (m_providerCliNotes.removeIf([](const auto &note) { return note.value() == cliBusyNote(); }))
        emit providerDirectoryChanged();
    if (m_cliInstallId.isEmpty() || m_cliInstallGeneration != m_connectionGeneration) {
        m_cliInstallId.clear();
        m_toolInstaller->dismiss();
        return;
    }
    // A read already in flight was answered before the helper finished: it can't
    // decide the outcome, so another read follows it.
    const bool earlierRead = m_providerReply && m_providerBusyId.isEmpty();
    m_cliAwaitingAfter = m_providerDirectoryReads;
    if (m_toolInstaller->state() == QStringLiteral("succeeded")) m_cliAwaitingDirectory = m_cliInstallId;
    requestProviderDirectory();
    if (earlierRead) m_providerDirectoryWanted = true;
    if (m_toolInstaller->state() == QStringLiteral("succeeded")) {
        m_cliRefreshOwed = true;
        sendOwedRefresh();
    }
}

void Controller::finishProviderRequest(QNetworkReply *reply, const QString &id, quint64 directoryRead) {
    const int status = reply->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
    const auto body = reply->isOpen() ? reply->read(maximumDirectoryBytes + 1) : QByteArray{};
    const auto object = body.size() <= maximumDirectoryBytes ? QJsonDocument::fromJson(body).object() : QJsonObject{};
    const auto code = object.value("code").toString();
    const bool redirected = reply->attribute(QNetworkRequest::RedirectionTargetAttribute).isValid();
    const bool sshBadRequestWithoutCode = status == 400 && m_mode == "ssh" && code.isEmpty();
    const bool unsupported = status == 404 || status == 405
        || (sshBadRequestWithoutCode && body == R"({"error":"invalid request"})");
    const bool invalidPeer = reply->property("headroomPinMismatch").toBool() || reply->property("headroomCertificateErrors").toBool();
    if (redirected || invalidPeer) m_providerCapability = ProviderCapability::Unavailable;
    else if (status == 403 && code == "tls_required") m_providerCapability = ProviderCapability::Insecure;
    else if (unsupported) m_providerCapability = ProviderCapability::Unsupported;
    else if (status == 401 || status == 403 || sshBadRequestWithoutCode) m_providerCapability = ProviderCapability::Unavailable;
    else if (id.isEmpty()) {
        if (status != 200 || reply->error() != QNetworkReply::NoError || !acceptProviderDirectory(object))
            m_providerCapability = ProviderCapability::Unavailable;
        else if (!m_cliAwaitingDirectory.isEmpty() && directoryRead > m_cliAwaitingAfter) {
            const auto installed = std::find_if(m_providerDirectory.cbegin(), m_providerDirectory.cend(),
                [&](const auto &candidate) { return candidate.id == m_cliAwaitingDirectory; });
            if (installed != m_providerDirectory.cend() && installed->cli.value("state").toString() == QStringLiteral("missing"))
                m_cliUnseen.insert(installed->id);
            m_cliAwaitingDirectory.clear();
        }
    } else {
        m_providerDirectoryWanted = true;
        auto entry = std::find_if(m_providerDirectory.begin(), m_providerDirectory.end(), [&](const auto &candidate) {
            return candidate.id == id;
        });
        Q_ASSERT(entry != m_providerDirectory.end());
        const auto updated = ProviderDirectory::parseEntry(object.value("provider"));
        const auto terms = status == 409 && code == "terms_required"
            ? ProviderDirectory::parseTerms(object.value("terms")) : QVariantMap{};
        if (status == 200 && reply->error() == QNetworkReply::NoError && updated && updated->id == id) {
            *entry = *updated;
            if (object.value("config_saved") == "unconfirmed")
                m_providerNotes.insert(id, QStringLiteral("Saved. The server couldn't confirm the change is safely on disk."));
            m_providerUsageWanted = true;
        } else if (!terms.isEmpty()) {
            entry->terms = terms;
            emit providerDirectoryChanged();
            emit providerTermsRequired(id, terms);
        } else if (status == 409 && (code == "locked_environment" || code == "config_unwritable")) {
            entry->lockedBy = code == "locked_environment" ? QStringLiteral("environment") : code;
        } else {
            m_providerErrors.insert(id, replyNote(code, displayName(entry->name), m_mode == "local" && ownedServerProcessId() > 0));
        }
    }
    if (m_providerCapability != ProviderCapability::Supported) {
        m_providerDirectory.clear();
        m_providerDirectoryWanted = false;
    }
    dropInvalidCliConsent();
    emit providerDirectoryChanged();
    fetchWantedProviderDirectory();
    if (m_providerUsageWanted) requestUsage();
}
