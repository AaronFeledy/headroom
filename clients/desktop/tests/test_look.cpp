#include "controller.h"
#include "http_assertions.h"
#include "instance.h"
#include "popup.h"
#include "scripted_backend.h"
#include "statemachine_assertions.h"
#include "tls_fixture.h"
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QJsonDocument>
#include <QLocalSocket>
#include <QQuickWindow>
#include <QTemporaryDir>
#include <QtTest>
#include <algorithm>

namespace {
const QByteArray lookPost("POST /api/v1/usage/look ");
const QByteArray usageGet("GET /api/v1/usage ");
const QByteArray refreshPost("POST /api/v1/usage/refresh ");
const QByteArray cursorPut("PUT /api/v1/providers/cursor/credentials ");
const QByteArray museRow(R"({"provider_name":"Muse","error":null,"is_success":true,"needs_reauth":false,"buckets":[],"account_presence":"absent"})");
const QByteArray cursorRow(R"({"provider_name":"Cursor","error":"Sign in","is_success":false,"needs_reauth":true,"buckets":[]})");
const QByteArray ipcPlain(R"({"command":"usage"})");
const QByteArray ipcLook(R"({"command":"usage","look":true})");

int recordCount(const QString &path, const QByteArray &marker) {
    QFile file(path);
    return file.open(QIODevice::ReadOnly) ? file.readAll().count(marker) : 0;
}

CredentialServiceOptions credentials() {
    CredentialServiceOptions options;
    options.enabled = false;
    return options;
}

class LookBackend {
public:
    bool listen(bool tls = false) {
        if (tls) TlsFixture::configure(m_tls);
        auto &server = tls ? static_cast<QTcpServer &>(m_tls) : m_tcp;
        QObject::connect(&server, &QTcpServer::pendingConnectionAvailable, &server, [this, &server] {
            while (auto socket = server.nextPendingConnection()) {
                QObject::connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
                const auto read = [this, socket] {
                    if (socket->property("handled").toBool()) return;
                    const auto bytes = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", bytes);
                    if (!bytes.isEmpty() && bytes.front() == char(0x16)) { socket->abort(); return; }
                    const auto headersEnd = bytes.indexOf("\r\n\r\n");
                    if (headersEnd < 0) return;
                    qsizetype contentLength = 0;
                    for (const auto &line : bytes.first(headersEnd).split('\n'))
                        if (line.toLower().startsWith("content-length:")) contentLength = line.sliced(15).trimmed().toLongLong();
                    if (bytes.size() < headersEnd + 4 + contentLength) return;
                    socket->setProperty("handled", true);
                    requests.append(bytes);
                    if (!holdPrefix.isEmpty() && bytes.startsWith(holdPrefix)) { held = socket; return; }
                    respond(socket, bytes);
                };
                QObject::connect(socket, &QTcpSocket::readyRead, socket, read);
                read();
            }
        });
        if (!server.listen(QHostAddress::LocalHost)) return false;
        url = QStringLiteral("%1://127.0.0.1:%2").arg(tls ? "https" : "http").arg(server.serverPort());
        return true;
    }

    void release() {
        holdPrefix.clear();
        if (held) respond(held, held->property("request").toByteArray());
    }

    int count(const QByteArray &prefix) const {
        return std::count_if(requests.cbegin(), requests.cend(), [&](const QByteArray &req) {
            return req.startsWith(prefix);
        });
    }

    QByteArray lookRequest() const {
        for (const auto &req : requests) if (req.startsWith(lookPost)) return req;
        return {};
    }

    QString url;
    QList<QByteArray> requests;
    QByteArray snapshot = '[' + museRow + ']';
    QByteArray holdPrefix;
    QByteArray usageHeaders, lookHeaders;
    int lookStatus = 202;

private:
    void respond(QTcpSocket *socket, const QByteArray &bytes) {
        if (bytes.startsWith(lookPost) && lookStatus == 0) { socket->abort(); return; }
        if (bytes.startsWith(lookPost)) socket->write(httpResponse(lookStatus, lookStatus == 202 ? R"({"status":"reading"})" : "", lookHeaders));
        else if (bytes.startsWith(usageGet)) socket->write(httpResponse(200, snapshot, usageHeaders));
        else if (bytes.startsWith(refreshPost)) socket->write(httpResponse(202, R"({"status":"accepted","retry_after_seconds":15})"));
        else if (bytes.startsWith("GET /api/v1/health ")) socket->write(httpResponse(200, R"({"status":"ok","version":"test","providers":[]})"));
        else socket->write(httpResponse(409, "{}"));
        socket->disconnectFromHost();
    }

    QTcpServer m_tcp;
    QSslServer m_tls;
    QPointer<QTcpSocket> held;
};

QString saveConnection(const QString &path, const QString &mode, const QString &url, const QString &token = {}) {
    SettingsService settings(path, false);
    auto saved = settings.value();
    saved.connectionMode = mode;
    saved.sshUrl = mode == "ssh" ? url : QString();
    saved.url = mode == "remote" ? url : QString();
    saved.token = token;
    saved.notifications = false;
    const auto error = settings.save(saved, true);
    if (!error.isEmpty() || !saved.url.startsWith("https:")) return error;
    saved.remoteCertificate = QString::fromUtf8(TlsFixture::certificate().toPem());
    return settings.save(saved, true);
}

// Use the same local-server framing as the CLI without blocking its in-process
// fixture event loop in InstanceService::request().
QByteArray ipc(InstanceService &instance, const QByteArray &request) {
    QLocalSocket socket;
    socket.connectToServer(instance.scopeName());
    if (!socket.waitForConnected(1000) || socket.write(request + '\n') != request.size() + 1) return {};
    QByteArray response;
    const bool replied = QTest::qWaitFor([&] {
        response += socket.readAll();
        return response.endsWith('\n');
    }, 2000);
    return replied ? response : QByteArray();
}

void installUsageHandler(InstanceService &instance, Controller &controller, bool legacy = false) {
    instance.setRequestHandler([&controller, legacy](const QByteArray &request) {
        const auto object = QJsonDocument::fromJson(request).object();
        if (object.value("command").toString() != "usage") return QByteArray();
        return QJsonDocument(controller.usageIPCResponse(legacy ? QJsonObject{} : object)).toJson(QJsonDocument::Compact);
    });
}
}

class LookTest : public QObject {
    Q_OBJECT
private slots:
    void initTestCase() {
        failOnStateMachineWarning();
        QVERIFY(TlsFixture::selectNativeTestBackend());
#ifndef Q_OS_WIN
        QVERIFY(m_runtime.isValid());
        m_previousRuntime = qgetenv("XDG_RUNTIME_DIR");
        qputenv("XDG_RUNTIME_DIR", QFile::encodeName(QFileInfo(m_runtime.path()).canonicalFilePath()));
#endif
    }
    void cleanupTestCase() {
#ifndef Q_OS_WIN
        if (m_previousRuntime.isNull()) qunsetenv("XDG_RUNTIME_DIR");
        else qputenv("XDG_RUNTIME_DIR", m_previousRuntime);
#endif
    }
    void init() {
        failOnStateMachineWarning();
        QVERIFY(m_dir.isValid());
        qputenv("HEADROOM_SSH_LOOK_FIXTURE_RECORD", m_dir.filePath("ssh-record").toUtf8());
        qputenv("HEADROOM_CREDENTIAL_FIXTURE_RECORD", m_dir.filePath("helper-record").toUtf8());
        qputenv("HEADROOM_CREDENTIAL_FIXTURE_MODE", "valid");
        QFile::remove(m_dir.filePath("ssh-record"));
        QFile::remove(m_dir.filePath("helper-record"));
        QFile::remove(path());
    }
    void cleanup() {
        qunsetenv("HEADROOM_SSH_LOOK_FIXTURE_RECORD");
        qunsetenv("HEADROOM_CREDENTIAL_FIXTURE_RECORD");
        qunsetenv("HEADROOM_CREDENTIAL_FIXTURE_MODE");
    }
    void windowLooksOverSelectedTransport_data() {
        QTest::addColumn<QString>("mode");
        QTest::newRow("Local") << "local";
        QTest::newRow("HTTPS-with-token") << "remote";
        QTest::newRow("SSH") << "ssh";
    }
    void windowLooksOverSelectedTransport() {
        QFETCH(QString, mode);
        const bool ssh = mode == "ssh", tls = mode == "remote";
        LookBackend backend;
        if (!ssh) QVERIFY(backend.listen(tls));
        QVERIFY(saveConnection(path(), mode, ssh ? "ssh://look-valid" : backend.url, tls ? "fixture-token" : "").isEmpty());
        const ManagedServerOptions local{QUrl(backend.url), m_dir.filePath("no-bundled-server")};
        Controller c(path(), nullptr, false, local, credentials(), sshOptions(), false);
        QQuickWindow window;
        TrayPopup popup(&window, true);
        c.watchWindowForLooks(window, false);
        QSignalSpy visible(&window, &QWindow::visibleChanged);
        c.refresh();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        const auto looks = [&] { return ssh ? sshLooks() : backend.count(lookPost); };
        popup.show();
        QVERIFY(c.m_look.floor.remainingTime() > 299000);
        QVERIFY(c.m_look.floor.remainingTime() <= 300000);
        QTRY_COMPARE(looks(), 1);
        QTRY_VERIFY(!c.m_look.reply);
        if (!ssh) {
            const auto req = backend.lookRequest();
            QVERIFY(req.endsWith("\r\n\r\n"));
            QVERIFY(HttpAssertions::hasHeader(req, "Content-Length", "0"));
            QCOMPARE(HttpAssertions::hasHeader(req, "Authorization"), tls);
            if (tls) QVERIFY(HttpAssertions::hasHeader(req, "Authorization", "Bearer fixture-token"));
        }
        popup.toggle({}, false);
        popup.toggle({}, false);
        QVERIFY(!QTest::qWaitFor([&] { return looks() > 1; }, 100));
        c.m_look.floor.setRemainingTime(0);
        popup.toggle({}, false);
        popup.toggle({}, false);
        QTRY_COMPARE(looks(), 2);
        QCOMPARE(visible.size(), 5);
    }
    void otherWindowEventsNeverLook_data() {
        QTest::addColumn<QString>("scenario");
        QTest::newRow("capture") << "capture";
        QTest::newRow("no-Muse-row") << "no-Muse";
        QTest::newRow("open-across-ticks-and-focus-change") << "ordinary";
    }
    void otherWindowEventsNeverLook() {
        QFETCH(QString, scenario);
        LookBackend backend; QVERIFY(backend.listen());
        if (scenario == "no-Muse") backend.snapshot = "[]";
        QVERIFY(saveConnection(path(), "remote", backend.url).isEmpty());
        Controller c(path(), nullptr, false, {}, credentials(), {}, false);
        QWindow window;
        c.watchWindowForLooks(window, scenario == "capture");
        c.refresh();
        QTRY_COMPARE(backend.count(usageGet), 1);
        QTRY_VERIFY(!c.state()["loading"].toBool());
        window.show();
        int expected = 0;
        if (scenario == "ordinary") {
            expected = 1;
            QTRY_COMPARE(backend.count(lookPost), expected);
            QTRY_VERIFY(!c.m_look.reply);
            c.m_look.floor.setRemainingTime(0);
        }
        QSignalSpy visibility(&window, &QWindow::visibleChanged);
        QWindow other; other.show(); other.requestActivate(); QTRY_VERIFY(other.isActive());
        window.requestActivate(); QTRY_VERIFY(window.isActive());
        window.resize(640, 480);
        for (int read = 2; read <= 4; ++read) {
            c.m_poll.start(0);
            QTRY_COMPARE(backend.count(usageGet), read);
            QTRY_VERIFY(!c.state()["loading"].toBool());
        }
        QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) > expected; }, 100));
        QCOMPARE(visibility.size(), 0);
    }
    void openingBeforeFirstSnapshot_data() {
        QTest::addColumn<bool>("hide");
        QTest::newRow("still-visible") << false;
        QTest::newRow("closed-before-snapshot") << true;
    }
    void openingBeforeFirstSnapshot() {
        QFETCH(bool, hide);
        LookBackend backend; QVERIFY(backend.listen()); backend.holdPrefix = usageGet;
        QVERIFY(saveConnection(path(), "remote", backend.url).isEmpty());
        Controller c(path(), nullptr, false, {}, credentials(), {}, false);
        QWindow window; c.watchWindowForLooks(window, false);
        c.refresh();
        QTRY_COMPARE(backend.count(usageGet), 1);
        window.show();
        QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
        if (hide) window.hide();
        backend.release();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        if (hide) QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
        else QTRY_COMPARE(backend.count(lookPost), 1);
    }
    void lookFailureIsSilent_data() {
        QTest::addColumn<int>("status");
        QTest::newRow("HTTP-404") << 404;
        QTest::newRow("HTTP-405") << 405;
        QTest::newRow("SSH-invalid-request") << 400;
        QTest::newRow("network-failure") << 0;
    }
    void lookFailureIsSilent() {
        QFETCH(int, status);
        const bool ssh = status == 400;
        LookBackend backend; QVERIFY(backend.listen());
        backend.lookStatus = status;
        QVERIFY(saveConnection(path(), ssh ? "ssh" : "remote", ssh ? "ssh://look-legacy" : backend.url).isEmpty());
        Controller c(path(), nullptr, false, {}, credentials(), sshOptions(), false);
        QWindow window; c.watchWindowForLooks(window, false);
        c.refresh();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        QSignalSpy changed(&c, &Controller::changed);
        QSignalSpy refreshChanged(&c, &Controller::refreshStatusChanged);
        QSignalSpy notice(c.notifications(), &Notifications::pendingChanged);
        const auto refreshBefore = c.refreshStatus();
        const auto looks = [&] { return ssh ? sshLooks() : backend.count(lookPost); };
        window.show();
        QTRY_VERIFY(!c.m_look.reply);
        QCOMPARE(looks(), 1);
        c.m_look.floor.setRemainingTime(0);
        window.hide(); window.show();
        if (status == 0) {
            QTRY_VERIFY(!c.m_look.reply);
            QCOMPARE(looks(), 2);  // Network failure is not proof of an old server.
        } else {
            QVERIFY(!QTest::qWaitFor([&] { return looks() > 1; }, 100));
        }
        QCOMPARE(c.state()["status"].toString(), QString("ready"));
        QCOMPARE(c.refreshStatus(), refreshBefore);
        QCOMPARE(changed.size(), 0);
        QCOMPARE(refreshChanged.size(), 0);
        QCOMPARE(notice.size(), 0);
        if (status == 0) return;
        LookBackend replacement; QVERIFY(replacement.listen());
        const QVariantMap patch = ssh ? QVariantMap{{"sshUrl", "ssh://look-valid"}} : QVariantMap{{"url", replacement.url}};
        QVERIFY(c.saveSettings(patch).isEmpty());
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        window.hide(); window.show();
        if (ssh) QTRY_COMPARE(looks(), 2);
        else QTRY_COMPARE(replacement.count(lookPost), 1);
    }
    void replacingSshConnectionCancelsLookBeforeLaunch() {
        QVERIFY(saveConnection(path(), "ssh", "ssh://look-legacy").isEmpty());
        QStringList finished; // Declared before the controller so it outlives every emission.
        Controller c(path(), nullptr, false, {}, credentials(), sshOptions(), false);
        QWindow window; c.watchWindowForLooks(window, false);
        c.refresh();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));

        connect(&c.m_sshNetwork, &QNetworkAccessManager::finished, &c, [&](QNetworkReply *reply) {
            const auto requestPath = reply->url().path();
            if (requestPath == QStringLiteral("/api/v1/usage") || requestPath == QStringLiteral("/api/v1/usage/look"))
                finished.append(requestPath);
        });
        window.show();
        QVERIFY(c.saveSettings({{"sshUrl", "ssh://look-valid"}}).isEmpty());
        QTRY_COMPARE(finished, QStringList({"/api/v1/usage/look", "/api/v1/usage"})); // Old look settled, and new usage GET completed.
        QCOMPARE(sshLooks(), 0);
        QCOMPARE(c.state()["status"].toString(), QString("ready"));

        window.hide(); window.show();
        QTRY_COMPARE(finished, QStringList({"/api/v1/usage/look", "/api/v1/usage", "/api/v1/usage/look"}));
        QCOMPARE(sshLooks(), 1); // Neither the old floor nor the old response blocks the new peer.
        QCOMPARE(c.state()["status"].toString(), QString("ready"));
        QCOMPARE(c.refreshStatus()["notice"].toString(), QString());
    }
    void replacingHttpConnectionAbortsLookSilently() {
        LookBackend oldBackend, newBackend;
        QVERIFY(oldBackend.listen());
        QVERIFY(newBackend.listen());
        oldBackend.holdPrefix = lookPost;
        QVERIFY(saveConnection(path(), "remote", oldBackend.url).isEmpty());
        auto lookError = QNetworkReply::NoError;
        QPointer<QNetworkReply> canceledReply;
        Controller c(path(), nullptr, false, {}, credentials(), {}, false);
        QWindow window; c.watchWindowForLooks(window, false);
        c.refresh();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));

        connect(&c.m_network, &QNetworkAccessManager::finished, &c, [&](QNetworkReply *reply) {
            if (reply->operation() == QNetworkAccessManager::PostOperation
                && reply->url().port() == QUrl(oldBackend.url).port()) {
                lookError = reply->error();
                canceledReply = reply;
            }
        });
        QSignalSpy changed(&c, &Controller::changed);
        QSignalSpy notices(c.notifications(), &Notifications::pendingChanged);
        window.show();
        QTRY_COMPARE(oldBackend.count(lookPost), 1);
        // Exercise invalidation before changing settings can clear Qt's connection cache.
        c.invalidateConnection();
        QTRY_COMPARE_WITH_TIMEOUT(lookError, QNetworkReply::OperationCanceledError, 2000);
        QTRY_VERIFY(!canceledReply);
        QCOMPARE(c.state()["status"].toString(), QString("ready"));
        QCOMPARE(changed.size(), 0);
        QCOMPARE(c.refreshStatus()["notice"].toString(), QString());
        QCOMPARE(notices.size(), 0);

        QVERIFY(c.saveSettings({{"url", newBackend.url}}).isEmpty());
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        window.hide(); window.show();
        QTRY_COMPARE(newBackend.count(lookPost), 1);
    }
    void lookDoesNotReadOrRecoverCredentials_data() {
        QTest::addColumn<int>("status");
        QTest::newRow("202") << 202;
        QTest::newRow("204") << 204;
    }
    void lookDoesNotReadOrRecoverCredentials() {
        QFETCH(int, status);
        auto options = credentials();
        options.enabled = true;
        options.helperPath = QStringLiteral(CREDENTIAL_FIXTURE_PATH);
        options.retryCooldownMs = 1;
        const auto starts = [&] { return recordCount(m_dir.filePath("helper-record"), "start\n"); };
        QList<int> withoutLook;
        for (const bool open : {false, true}) {
            QFile::remove(m_dir.filePath("helper-record"));
            LookBackend backend; QVERIFY(backend.listen(true)); backend.lookStatus = status;
            backend.snapshot = '[' + museRow + ',' + cursorRow + ']';
            QVERIFY(saveConnection(path(), "remote", backend.url, "fixture-token").isEmpty());
            Controller c(path(), nullptr, false, {}, options, {}, false);
            QWindow window; c.watchWindowForLooks(window, false);
            c.refresh();
            QTRY_COMPARE(backend.count(cursorPut), 1);
            QTRY_VERIFY(!c.m_credentials.busy());
            if (open) {
                window.show();
                QTRY_COMPARE(backend.count(lookPost), 1);
                QTRY_VERIFY(!c.m_look.reply);
            }
            QVERIFY(!QTest::qWaitFor([&] { return backend.count(usageGet) > 1; }, 100));
            QVERIFY(!c.m_credentials.busy());
            const QList<int> counts{backend.count(usageGet), backend.count(cursorPut), starts()};
            if (open) QCOMPARE(counts, withoutLook);
            else { QCOMPARE(counts, (QList<int>{1, 1, 1})); withoutLook = counts; }
        }
    }
    void busySkipsRatherThanQueues_data() {
        QTest::addColumn<QByteArray>("busyRequest");
        QTest::newRow("cache-read") << usageGet;
        QTest::newRow("refresh") << refreshPost;
        QTest::newRow("gate-busy-flag") << QByteArray();
    }
    void busySkipsRatherThanQueues() {
        QFETCH(QByteArray, busyRequest);
        LookBackend backend; QVERIFY(backend.listen());
        QVERIFY(saveConnection(path(), "remote", backend.url).isEmpty());
        Controller c(path(), nullptr, false, {}, credentials(), {}, false);
        QWindow window; c.watchWindowForLooks(window, false);
        c.refresh();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        backend.holdPrefix = busyRequest;
        if (busyRequest == usageGet) c.refresh();
        else if (busyRequest == refreshPost) c.requestRefresh();
        else c.m_resetBusy = true;
        if (!busyRequest.isEmpty()) QTRY_COMPARE(backend.count(busyRequest), busyRequest == usageGet ? 2 : 1);
        window.show();
        QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
        backend.release();
        c.m_resetBusy = false;
        QTRY_VERIFY(!c.state()["loading"].toBool());
        // End an accepted refresh's regular recovery round without issuing any extra request.
        if (busyRequest == refreshPost) c.endRefreshWindow();
        QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
        window.hide(); window.show();
        QTRY_COMPARE(backend.count(lookPost), 1);
    }
    void plaintextBearerNeverLeavesOnLook() {
        LookBackend backend; QVERIFY(backend.listen());
        QVERIFY(saveConnection(path(), "remote", backend.url, "fixture-token").isEmpty());
        Controller c(path(), nullptr, false, {}, credentials(), {}, false);
        QWindow window; c.watchWindowForLooks(window, false);
        InstanceService instance(path());
        QVERIFY2(instance.start() == InstanceService::Result::Primary, qPrintable(instance.error()));
        installUsageHandler(instance, c);
        c.refresh();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        window.show();
        QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
        QVERIFY(!ipc(instance, ipcLook).isEmpty());
        QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
        QVERIFY(c.saveSettings({{"forgetToken", true}}).isEmpty());
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        window.hide(); window.show();
        QTRY_COMPARE(backend.count(lookPost), 1);
        QVERIFY(!HttpAssertions::hasHeader(backend.lookRequest(), "Authorization"));
    }
    void lookDoesNotUseBackendCookies() {
        LookBackend backend; QVERIFY(backend.listen());
        const QByteArray usageCookie("hr_fixture=before");
        backend.usageHeaders = "Set-Cookie: " + usageCookie + "; Path=/\r\n";
        backend.lookHeaders = "Set-Cookie: hr_fixture=after; Path=/\r\n";
        QVERIFY(saveConnection(path(), "remote", backend.url).isEmpty());
        Controller c(path(), nullptr, false, {}, credentials(), {}, false);
        QWindow window; c.watchWindowForLooks(window, false);
        c.refresh();
        QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        backend.usageHeaders.clear();

        // Prove the ordinary GET really stored a cookie on this backend.
        c.refresh();
        QTRY_VERIFY(!c.state()["loading"].toBool());
        QCOMPARE(backend.count(usageGet), 2);
        QVERIFY(HttpAssertions::hasHeader(backend.requests.constLast(), "Cookie", usageCookie));

        window.show();
        QTRY_VERIFY(!c.m_look.reply);
        QCOMPARE(backend.count(lookPost), 1);
        QVERIFY(!HttpAssertions::hasHeader(backend.lookRequest(), "Cookie"));

        // The look response must not replace the cookie used by regular reads.
        c.refresh();
        QTRY_VERIFY(!c.state()["loading"].toBool());
        QCOMPARE(backend.count(usageGet), 3);
        QVERIFY(HttpAssertions::hasHeader(backend.requests.constLast(), "Cookie", usageCookie));
    }
    void ipcLookUsesCachedSnapshot_data() {
        QTest::addColumn<QString>("scenario");
        QTest::newRow("Muse-window-hidden") << "Muse";
        QTest::newRow("no-Muse-row") << "no-Muse";
        QTest::newRow("no-snapshot") << "no-snapshot";
        QTest::newRow("older-handler-ignores-extra-member") << "legacy";
    }
    void ipcLookUsesCachedSnapshot() {
        QFETCH(QString, scenario);
        LookBackend backend; QVERIFY(backend.listen());
        if (scenario == "no-Muse") backend.snapshot = "[]";
        if (scenario == "legacy") backend.snapshot = '[' + cursorRow + ']';
        QVERIFY(saveConnection(path(), "remote", backend.url).isEmpty());
        Controller c(path(), nullptr, false, {}, credentials(), {}, false);
        QWindow window; c.watchWindowForLooks(window, false);
        InstanceService instance(path());
        QVERIFY2(instance.start() == InstanceService::Result::Primary, qPrintable(instance.error()));
        installUsageHandler(instance, c, scenario == "legacy");
        if (scenario != "no-snapshot") {
            c.refresh();
            QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
        }
        if (scenario == "legacy") c.m_lastGood = 123;
        const auto plain = ipc(instance, ipcPlain);
        QVERIFY(QJsonDocument::fromJson(plain).object().value("ok").toBool());
        QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
        QCOMPARE(ipc(instance, ipcLook), plain);
        if (scenario == "legacy") {
            const QByteArray expected(
                R"({"last_good":123,"ok":true,"result":[{"account":null,"account_presence":"present","buckets":[],"display_name":"Cursor","error":"Sign in","fetch_status":null,"is_success":false,)"
                R"("needs_reauth":true,"provider_name":"Cursor","provider_type":"Cursor","rate_limit_reset_credits":null,"reset_automation":null,"usage_details":null}],"status":"ready"})"
                "\n");
            QCOMPARE(plain, expected);
            installUsageHandler(instance, c);
            QCOMPARE(ipc(instance, ipcPlain), expected);
            QCOMPARE(ipc(instance, ipcLook), expected);
        }
        if (scenario == "Muse") {
            QVERIFY(!window.isVisible());
            QVERIFY(c.visibleProviders().isEmpty()); // The raw, absent Muse row still opts in.
            QTRY_COMPARE(backend.count(lookPost), 1);
            QTRY_VERIFY(!c.m_look.reply);
            QCOMPARE(ipc(instance, ipcLook), plain);
            QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) > 1; }, 100));
            window.show(); // This open is inside the floor; IPC below is not.
            c.m_look.floor.setRemainingTime(0);
            QCOMPARE(ipc(instance, ipcPlain), plain);
            QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) > 1; }, 100));
        } else {
            QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
            if (scenario == "no-snapshot") {
                c.refresh();
                QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
                QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) != 0; }, 100));
            }
        }
    }
    void ipcLookWorksWithoutWindowWatchAndRespectsCaptureAndOfflineGates() {
        LookBackend backend; QVERIFY(backend.listen());
        QVERIFY(saveConnection(path(), "remote", backend.url).isEmpty());

        {
            Controller c(path(), nullptr, false, {}, credentials(), {}, false);
            c.refresh();
            QTRY_COMPARE(c.state()["status"].toString(), QString("ready"));
            const auto reply = c.usageIPCResponse({{"command", "usage"}, {"look", true}});
            QVERIFY(reply.value("ok").toBool());
            QTRY_COMPARE(backend.count(lookPost), 1);
            QTRY_VERIFY(!c.m_look.reply);

            c.m_look.floor.setRemainingTime(0);
            c.fail(QStringLiteral("Offline for test"), QStringLiteral("api"));
            QCOMPARE(c.state()["status"].toString(), QString("offline"));
            c.usageIPCResponse({{"command", "usage"}, {"look", true}});
            QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) > 1; }, 100));
        }

        {
            Controller capture(path(), nullptr, false, {}, credentials(), {}, false, true);
            capture.refresh();
            QTRY_COMPARE(capture.state()["status"].toString(), QString("ready"));
            capture.usageIPCResponse({{"command", "usage"}, {"look", true}});
            QVERIFY(!QTest::qWaitFor([&] { return backend.count(lookPost) > 1; }, 100));
        }
    }
private:
    QTemporaryDir m_dir;
#ifndef Q_OS_WIN
    QTemporaryDir m_runtime{QStringLiteral("/tmp/hr-look-XXXXXX")};
    QByteArray m_previousRuntime;
#endif
    QString path() const { return m_dir.filePath("settings.json"); }
    int sshLooks() const { return recordCount(m_dir.filePath("ssh-record"), "look\n"); }
    static SshOptions sshOptions() { return {QStringLiteral(SSH_FIXTURE_PATH), 2000}; }
};

QTEST_MAIN(LookTest)
#include "test_look.moc"
