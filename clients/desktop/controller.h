#pragma once
#include <QObject>
#include <QHash>
#include <QDeadlineTimer>
#include "warning.h"
#include "notifications.h"
#include <QNetworkAccessManager>
#include <QNetworkReply>
#include <QPointer>
#include <QTimer>
#include <QVariantList>
#include <QSet>
#include <QSslCertificate>
#include "settings.h"
#include "managedserver.h"
#include "providerdirectory.h"
#include "credentialservice.h"
#include "sshnetwork.h"
#include "tlsproof.h"
#include "resetpolicy.h"
#include "reminders.h"
#include "credittracker.h"
#include "trayvisual.h"
#include "toolinstall.h"

class QWindow;

class Controller : public QObject {
    Q_OBJECT
    Q_PROPERTY(Notifications *notifications READ notifications CONSTANT)
    Q_PROPERTY(QVariantList providers READ providers NOTIFY providersChanged)
    // Dashboard model: raw providers, except that a transiently failed provider
    // may carry its last successful reading as clearly labelled stale meters.
    Q_PROPERTY(QVariantList displayProviders READ displayProviders NOTIFY providersChanged)
    // Rows with a found sign-in that the user has not hidden, in saved order.
    Q_PROPERTY(QVariantList visibleProviders READ visibleProviders NOTIFY providersChanged)
    // Built-in directory (when available), merged with reported usage rows.
    Q_PROPERTY(QVariantList providerStatus READ providerStatus NOTIFY providerDirectoryChanged)
    Q_PROPERTY(QString providersCapability READ providersCapability NOTIFY providerDirectoryChanged)
    Q_PROPERTY(QString providersHint READ providersHint NOTIFY providerDirectoryChanged)
    Q_PROPERTY(QVariantList hiddenWithoutRow READ hiddenWithoutRow NOTIFY providerDirectoryChanged)
    // The open install consent and this connection's CLI install: consent_id,
    // provider_id, state, status_text, bytes_done, bytes_total.
    Q_PROPERTY(QVariantMap providerCliInstall READ providerCliInstall NOTIFY providerCliInstallChanged)
    Q_PROPERTY(QVariantMap refreshStatus READ refreshStatus NOTIFY refreshStatusChanged)
    Q_PROPERTY(int retrySeconds READ retrySeconds NOTIFY retrySecondsChanged)
    Q_PROPERTY(QVariantMap state READ state NOTIFY changed)
    Q_PROPERTY(QVariantMap settings READ settings NOTIFY settingsChanged)
    Q_PROPERTY(QVariantList diagnostics READ diagnostics NOTIFY diagnosticsChanged)
    Q_PROPERTY(QVariantMap resetAction READ resetAction NOTIFY changed)
    // Provider name the tray meter shows: the first provider, or the one
    // closest to a limit when Settings asks the tray to follow it.
    Q_PROPERTY(QString trayProvider READ trayProvider NOTIFY changed)
public:
    explicit Controller(const QString &configPath = {}, QObject *parent = nullptr,
                        bool allowAutomaticMigration = true, ManagedServerOptions serverOptions = {},
                        CredentialServiceOptions credentialOptions = {}, SshOptions sshOptions = {},
                        bool startPolling = true, bool captureMode = false);
    ~Controller() override;
    Notifications *notifications() { return &m_notificationCenter; }
    // Raw server model for IPC/CLI, notifications, warning transitions,
    // credentials, and reset eligibility. Never carries stale readings.
    QVariantList providers() const;
    QVariantList displayProviders() const;
    QVariantList visibleProviders() const;
    QVariantList providerStatus() const;
    QString providersCapability() const;
    QString providersHint() const;
    QVariantList hiddenWithoutRow() const;
    QVariantMap refreshStatus() const;
    int retrySeconds() const;
    QVariantMap state() const;
    QVariantMap settings() const;
    // True while a saved http:// remote should first try token-verified HTTPS.
    // Other authenticated requests wait so the bearer is not sent in plain text.
    bool remoteVerificationPending() const;
    bool requiresHttpsUpgrade() const;
    QVariantList diagnostics() const { return m_diagnostics; }
    Q_INVOKABLE void clearDiagnostics();
    Q_INVOKABLE QString diagnosticText() const;
    // C++ integration only; UpdateService supplies safe, authored summaries.
    void logUpdate(const QString &message) { log(QStringLiteral("update"), message); }
    // C++ integration only: the bearer token is never a QML property.
    QString backendUrl() const;
    QString backendToken() const;
    QSslCertificate backendCertificate() const;
    bool startupPreference() const { return m_settingsService.value().startup; }
    bool startupMigrationPending() const { return m_settingsService.value().startupMigrationPending; }
    QString settingsPath() const { return m_settingsService.path(); }
    QString saveStartupPreference(bool enabled);
    QString completeStartupMigration();
    QSize windowSize() const { return m_settingsService.value().windowSize; }
    QString saveWindowSize(const QSize &size) { return m_settingsService.saveWindowSize(size); }
    // C++ integration seam for update preparation; attached/remote servers are untouched.
    void stopOwnedServer() { m_server.stopOwned(); }
    void requestServerRestart(const QJsonObject &request, bool busy, std::function<void(const QJsonObject &)> reply)
    { m_server.requestRestart(request, busy, std::move(reply)); }
    qint64 ownedServerProcessId() const { return m_server.ownedProcessId(); }
    QString ownedServerExecutablePath() const { return m_server.ownedExecutablePath(); }
    // Internal cache read of GET /api/v1/usage: startup, reconnects, settings,
    // post-update checks, and recovery polling. Never forces a provider fetch.
    Q_INVOKABLE virtual void refresh();
    // Explicit user action: POST /api/v1/usage/refresh over the selected
    // transport, then bounded cache reads while the server refetches.
    Q_INVOKABLE virtual void requestRefresh();
    void watchWindowForLooks(QWindow &window, bool capture);
    QJsonObject usageIPCResponse(const QJsonObject &request);
    Q_INVOKABLE QString readingAgeLabel(qint64 observedAt) const;
    Q_INVOKABLE QString retryStatusLabel(const QVariantMap &provider) const;
    QVariantMap resetAction() const;
    // Display-ready kind text for one provider row, including read-only rows
    // with no reset action. Composed only by the reset policy.
    Q_INVOKABLE QVariantMap resetKindContent(const QString &name) const;
    // DO NOT test this button, endpoint, or any code that could trigger a reset.
    // A reset is valuable and irreversible; the skip-only tests are intentional.
    Q_INVOKABLE bool prepareReset(const QString &provider);
    Q_INVOKABLE void cancelResetConfirmation();
    // Records which listed kind the options are about. Selection only: the
    // reset policy still decides whether that kind may be used or armed.
    Q_INVOKABLE bool selectResetKind(const QString &kind);
    Q_INVOKABLE void consumeReset();
    Q_INVOKABLE bool scheduleReset();
    Q_INVOKABLE void cancelScheduledReset();
    Q_INVOKABLE QVariantMap resetState(const QString &provider) const;
    Q_INVOKABLE QString warningColor(int severity) const;
    Q_INVOKABLE QString displayName(const QString &provider) const;
    Q_INVOKABLE QVariantMap loginCopy(const QVariantMap &provider) const;
    // Keys: mode, url, token, interval, notifications, forgetToken, sshUrl,
    // shareBrowserSignIns, trayProvider, unusedReminders, showRemaining. Absent keys keep their
    // values, except that an absent or empty token keeps the saved token only for
    // the same address, so a token is never carried to another server.
    Q_INVOKABLE QString saveSettings(const QVariantMap &patch);
    Q_INVOKABLE QVariantMap concern(const QString &provider, const QVariantMap &bucket) const;
    Q_INVOKABLE bool isPercent(const QVariantMap &bucket) const;
    Q_INVOKABLE QStringList detailRows(const QVariantMap &provider) const;
    Q_INVOKABLE QStringList detailSummary(const QVariantMap &provider) const;
    Q_INVOKABLE QVariantMap creditInfo(const QVariantMap &provider) const;
    Q_INVOKABLE QVariantMap claimCreditDelta(const QString &provider);
    Q_INVOKABLE QVariantMap pendingCreditDelta(const QString &provider) const;
    Q_INVOKABLE QVariantList notches(const QString &provider, const QVariantMap &bucket) const;
    Q_INVOKABLE QVariantMap pacing(const QString &provider, const QVariantMap &bucket) const;
    Q_INVOKABLE QString countdown(const QString &timestamp) const;
    Q_INVOKABLE QString resetTimeLabel(const QString &timestamp) const;
    Q_INVOKABLE void setPrimary(const QString &name);
    // Signed-out or expired cards return on sign-in; other hides persist until Show.
    Q_INVOKABLE bool hideProvider(const QString &name);
    Q_INVOKABLE bool showProvider(const QString &rowKey);
    Q_INVOKABLE void requestProviderDirectory();
    // Returns a synchronous refusal, or an empty string if handled.
    Q_INVOKABLE QString setProviderEnabled(const QString &id, bool enabled, const QString &termsId);
    // C++ integration only: the installer of a provider's CLI in Local mode.
    void setToolInstaller(ToolInstallService *installer);
    // C++ integration only: whether the installer may run changed outside the controller.
    void providerCliGateChanged();
    QVariantMap providerCliInstall() const;
    // Opens consent for the row's install or update, snapshotting the directory entry.
    Q_INVOKABLE void requestProviderCliInstall(const QString &id);
    // Starts the helper only while the consent's connection and entry are unchanged.
    Q_INVOKABLE void confirmProviderCliInstall();
    Q_INVOKABLE void cancelProviderCliConsent();
    Q_INVOKABLE void cancelProviderCliInstall();
    Q_INVOKABLE void dismissProviderCliInstall();
    Q_INVOKABLE void setShowRemaining(bool enabled);
    bool showRemaining() const { return m_settingsService.value().showRemaining; }
    Q_INVOKABLE void copyText(const QString &text);
    QString primary() const;
    QString trayProvider() const;
    // Meter id the tray ring shows; empty shows the provider's first meter.
    QString trayMeter() const;
    Q_INVOKABLE void moveProvider(const QString &source, const QString &target, bool after);
signals:
    void changed();
    void diagnosticsChanged();
    void providersChanged();
    void providerDirectoryChanged();
    void settingsChanged();
    void refreshStatusChanged();
    void retrySecondsChanged();
    void providerTermsRequired(const QString &id, const QVariantMap &terms);
    void providerCliInstallChanged();
    void creditDeltasChanged();
protected:
    void acceptSnapshot(const QVariantList &providers);
    bool acceptProviderDirectory(const QJsonObject &reply);
private:
    friend class ProviderControlTest; // Seed a busy latch without invoking a reset.
    friend class LookTest;
    void requestLook();
    void cancelLook();
    struct LookConnection {
        QDeadlineTimer floor;
        QPointer<QNetworkReply> reply;
        bool unsupported = false;
    };
    LookConnection m_look;
    quint64 m_lookSnapshotGeneration = 0;
    enum class ConnectionStatus { Setup, Connecting, Offline, Ready };
    enum class Request { None, Usage, Refresh, Proof };
    enum class ProviderCapability { Unknown, Supported, Unsupported, Insecure, Unavailable };
    static QString requestName(Request request);
    void startRequest(Request request);
    static QString connectionStatusName(ConnectionStatus status);
    QString providerTypeFor(const QString &name) const;
    struct RetainedReading {
        QVariantList buckets;
        QVariantMap pacing; // Last successfully displayed snapshot's per-meter estimates.
        QString fetchedAt, epoch, source;
        qint64 observedAt = 0;      // desktop time this reading was first seen
        quint64 snapshotSerial = 0; // last accepted snapshot in which the provider succeeded
    };
    // Returns the meter targets whose session became available again in this pass.
    QSet<QString> updateMeterStates();
    void updateTrayProvider();
    void fail(const QString &message, const QString &kind = "network");
    void log(const QString &category, const QString &message);
    void resetRetry();
    void cancel();
    void requestUsage();
    void refreshUsage(bool userRequested);
    void requestProviderRefresh();
    void fetchWantedProviderDirectory();
    void cancelProviderRequest();
    void clearProviderDirectory();
    std::optional<ServerConnection> verifiedProviderTransport() const;
    void sendProviderRequest(const ServerConnection &transport, const QString &id, const QByteArray &body);
    void finishProviderRequest(QNetworkReply *reply, const QString &id, quint64 directoryRead);
    bool providerCliOffered(const ProviderDirectory::Entry &entry) const;
    QVariantMap providerCliRow(const ProviderDirectory::Entry &entry) const;
    struct CliConsent { QString id, state, platform, installDir; quint64 generation = 0; };
    bool cliConsentMatches(const CliConsent &consent) const;
    void dropInvalidCliConsent();
    void finishProviderCliInstall();
    void sendOwedRefresh();
    QNetworkRequest backendRequest(const QUrl &url, const ServerConnection &transport) const;
    QNetworkAccessManager *transportNetwork();
    void guardReply(QNetworkReply *reply, const ServerConnection &transport, int deadlineMs, qint64 maximumBytes);
    bool rejectRedirectOrToken(int status, bool redirected);
    void reportNetworkFailure(bool certificateFailure);
    void acceptRefresh(const QByteArray &body);
    void limitRefresh(const QByteArray &body);
    void noteRefresh(const QString &kind, const QString &summary);
    void runRecoveryStep();
    void endRefreshWindow();
    bool refreshObserved(const QVariantList &providers) const;
    void syncRefreshClock();
    void syncOfflineCountdown();
    void invalidateConnection();
    void markBackendUnavailable(bool outage, const QString &message = {});
    void retainReadings(const QVariantList &providers, bool removeMissing);
    bool restoreSignedInProviders();
    bool transientRecoveryActive() const;
    void syncConnection();
    void verifyRemote(bool upgrade);
    QVariantMap resetReading(const QString &provider) const;
    QVariantMap resetAutomation(const QString &provider) const;
    bool resetReadingFresh(const QString &provider) const;
    ResetPolicy::Facts resetFacts(const QString &provider) const;
    bool resetAwaitingUsage(const QString &provider) const;
    QString resetConnectionIdentity() const;
    QString resetReceiptPath(const QString &provider) const;
    QStringList legacyResetReceiptPaths() const;
    void observeResetUsage();
    void submitReset();
    void cancelResetRequest();
    ServerConnection resetTransport() const;
    QNetworkRequest resetRouteRequest(const QString &provider, const QString &route) const;
    void cancelAutomationRequest();
    void finishAutomationRequest(QNetworkReply *reply, bool arming, const QString &provider);
    QString creditConnectionScope() const;
    Notifications m_notificationCenter;
    QStringList m_order;
    SettingsService m_settingsService;
    Reminders m_reminders;
    QString m_reminderError;
    CreditTracker m_creditTracker;
    QString m_creditTrackerError;
    QString m_mode = "remote", m_url, m_token, m_sshUrl, m_message;
    ConnectionStatus m_status = ConnectionStatus::Setup;
    Request m_request = Request::None;
    int m_interval = 60, m_retryAttempt = 0;
    QString m_errorKind;
    QVariantList m_diagnostics;
    QHash<QString, QString> m_diagnosticAttempts;
    void recordProviderDiagnostics(const QVariantList &providers);
    bool m_notifications = true;
    bool m_startPolling = true;
    bool m_captureMode = false;
    bool m_waitingForUsageRetry = false;
    qint64 m_lastGood = 0;
    QVariantList m_providers;
    // Session-only presentation cache: successful buckets and pacing, never action metadata.
    QHash<QString, RetainedReading> m_retained;
    QHash<QString, qint64> m_transientSince;
    QSet<QString> m_maskedProviders; // raw entries masked by a backend failure, not by the server
    quint64 m_snapshotSerial = 0, m_connectionGeneration = 0;
    std::optional<quint64> m_verifiedProviderGeneration;
    QList<ProviderDirectory::Entry> m_providerDirectory;
    ProviderCapability m_providerCapability = ProviderCapability::Unknown;
    QPointer<QNetworkReply> m_providerReply;
    QString m_providerBusyId;
    QHash<QString, QString> m_providerNotes, m_providerErrors;
    bool m_providerDirectoryWanted = false, m_providerUsageWanted = false;
    QPointer<ToolInstallService> m_toolInstaller;
    std::optional<CliConsent> m_cliConsent;
    // The install started on m_cliInstallGeneration; a later connection never acts on it.
    QString m_cliInstallId;
    quint64 m_cliInstallGeneration = 0;
    // Directory reads sent so far; an install's outcome is checked only by a read
    // numbered after m_cliAwaitingAfter, which was sent once the helper had finished.
    quint64 m_providerDirectoryReads = 0, m_cliAwaitingAfter = 0;
    QString m_cliAwaitingDirectory;
    // A successful install wants one reading; sent as soon as a refresh is allowed.
    bool m_cliRefreshOwed = false;
    QSet<QString> m_cliUnseen;
    QHash<QString, QString> m_providerCliNotes;
    bool m_backendOutage = false;
    // Explicit refresh bookkeeping. Timers are bounded and never repeat the POST.
    QTimer m_recovery, m_refreshClock;
    QHash<QString, QString> m_refreshBaseline;
    QString m_refreshKind, m_refreshSummary;
    qint64 m_refreshAcceptedAt = 0, m_refreshAllowedAt = 0, m_refreshNoticeUntil = 0;
    int m_recoveryStep = 0;
    using MeterKey = QPair<QString, QString>;
    QHash<MeterKey, Usage::WarningState> m_warningStates;
    QHash<MeterKey, QVariantMap> m_concerns;
    // The row and meter the tray follows in "constrained" mode; an empty key
    // shows the first provider.
    TrayVisual::Selection m_tray;
    QNetworkAccessManager m_network;
    QNetworkAccessManager m_localNetwork;
    SshNetworkAccessManager m_sshNetwork;
    ManagedServer m_server;
    CredentialService m_credentials;
    TlsProofService m_tlsProof;
    qint64 m_nextUpgradeAttempt = 0;
    bool m_proofAttempted = false;
    QPointer<QNetworkReply> m_reply;
    QPointer<QNetworkReply> m_resetReply;
    QPointer<QNetworkReply> m_automationReply;
    QString m_resetProvider = "Codex", m_resetConfirmation, m_resetMessage, m_resetBlockedReceipt;
    bool m_resetBusy = false;
    // Session-only kind choice for the open options and the redeem request.
    QString m_resetKind;
    QTimer m_poll, m_clock, m_offlineCountdown;
};
