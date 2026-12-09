#include "managedserver.h"
#include "usagefixture.h"
#include "tls_fixture.h"
#include "statemachine_assertions.h"

#include <QFile>
#include <QJsonDocument>
#include <QSignalSpy>
#include <QTcpServer>
#include <QTcpSocket>
#include <QTemporaryDir>
#include <QtTest>

// Answers the local health probe so ManagedServer attaches without owning it.
class AttachedServer : public QTcpServer {
public:
    AttachedServer() {
        connect(this, &QTcpServer::newConnection, this, [this] {
            while (auto socket = nextPendingConnection()) {
                connect(socket, &QTcpSocket::readyRead, socket, [socket] {
                    const QByteArray request = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", request);
                    if (!request.contains("\r\n\r\n")) return;
                    const QByteArray body = R"({"status":"ok","version":"dev","providers":[]})";
                    socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                    socket->disconnectFromHost();
                });
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            }
        });
    }
};

class ServerRestartTest : public QObject {
    Q_OBJECT
private:
    QJsonObject request(const QString &path) const {
        return {{"schema", 1}, {"product", "Headroom"}, {"command", "restart-server"}, {"config_path", path}};
    }
    static QString diagnosis(const ManagedServer &server, const QSignalSpy &failures) {
        QStringList parts{QStringLiteral("state=") + server.state()};
        for (const auto &failure : failures) parts << failure.at(1).toString() + QStringLiteral(": ") + failure.at(0).toString();
        return parts.join(QStringLiteral("; "));
    }
    ManagedServerOptions options() const {
        QTcpServer reservation;
        if (!reservation.listen(QHostAddress::LocalHost)) qFatal("Cannot reserve fixture port");
        ManagedServerOptions value;
        value.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(reservation.serverPort()));
        value.executablePath = QStringLiteral(FIXTURE_PATH);
        value.restartLimit = 0;
        // Slow CI hosts can take over a second to start the fixture's TLS
        // identity.
        value.sessionHandshakeTimeoutMs = 5000;
        return value;
    }
private slots:
    void initTestCase() { QVERIFY(TlsFixture::selectNativeTestBackend()); }
    void init() { failOnStateMachineWarning(); }
    void cleanup() {
        qunsetenv("HEADROOM_FIXTURE_CONFIG_PATH");
        qunsetenv("HEADROOM_FIXTURE_MODE");
    }
    void declinesWithoutOwnership_data() {
        QTest::addColumn<QString>("mode");
        QTest::addColumn<bool>("busy");
        QTest::addColumn<QString>("result");
        QTest::newRow("remote") << "remote" << false << "not_owner";
        QTest::newRow("local-unowned") << "local" << false << "not_owner";
        QTest::newRow("update-busy") << "local" << true << "busy";
    }
    void declinesWithoutOwnership() {
        QFETCH(QString, mode); QFETCH(bool, busy); QFETCH(QString, result);
        ManagedServer server(options()); server.configure(mode, {});
        QJsonObject response;
        server.requestRestart(request(QDir::tempPath() + "/config.yaml"), busy, [&](const auto &value) { response = value; });
        QCOMPARE(response.value("result").toString(), result);
        QVERIFY(response.value("ok").toBool()); QVERIFY(!server.ownsProcess());
    }
    void rejectsInvalidRequest() {
        ManagedServer server(options()); QJsonObject response;
        server.requestRestart(request("relative.yaml"), false, [&](const auto &value) { response = value; });
        QCOMPARE(response.value("ok").toBool(), false);
        QVERIFY(!response.value("error").toString().isEmpty());
    }
    void controllerReadsReplacementSnapshot() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString path = dir.filePath("config.yaml");
        QFile config(path); QVERIFY(config.open(QIODevice::WriteOnly)); config.close();
        qputenv("HEADROOM_FIXTURE_CONFIG_PATH", path.toUtf8());
        Controller controller(dir.filePath("settings.json"), nullptr, false, options(), TestUsage::disabledCredentials());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "local"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE_WITH_TIMEOUT(controller.state()["status"].toString(), QString("ready"), 15000);
        QCOMPARE(controller.providers().size(), 0);
        const auto originalPid = controller.ownedServerProcessId();
        qputenv("HEADROOM_FIXTURE_MODE", "controller-recovery");
        QJsonObject response;
        controller.requestServerRestart(request(path), false, [&](const auto &value) { response = value; });
        QTRY_COMPARE_WITH_TIMEOUT(response.value("result").toString(), QString("restarted"), 15000);
        QTRY_COMPARE_WITH_TIMEOUT(controller.providers().size(), 2, 15000);
        QCOMPARE(controller.state()["status"].toString(), QString("ready"));
        QVERIFY(controller.ownedServerProcessId() != originalPid);
    }
    void attachedServerIsNeverRestarted() {
        AttachedServer attached; QVERIFY(attached.listen(QHostAddress::LocalHost));
        auto configured = options();
        configured.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(attached.serverPort()));
        ManagedServer server(configured); QSignalSpy ready(&server, &ManagedServer::available);
        server.configure("local", {}); server.ensureAvailable();
        QTRY_COMPARE_WITH_TIMEOUT(ready.size(), 1, 15000);
        QVERIFY(server.isAttached()); QVERIFY(!server.ownsProcess());
        QJsonObject response;
        server.requestRestart(request(QDir::tempPath() + "/config.yaml"), false, [&](const auto &value) { response = value; });
        QCOMPARE(response.value("result").toString(), QString("not_owner"));
        QVERIFY(attached.isListening()); QVERIFY(server.isAttached());
    }
    void relaunchesAfterFailedRestart() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString path = dir.filePath("config.yaml");
        QFile config(path); QVERIFY(config.open(QIODevice::WriteOnly)); config.close();
        qputenv("HEADROOM_FIXTURE_CONFIG_PATH", path.toUtf8());
        ManagedServer server(options()); QSignalSpy ready(&server, &ManagedServer::available);
        server.configure("local", {}); server.ensureAvailable();
        QTRY_COMPARE_WITH_TIMEOUT(ready.size(), 1, 15000);
        const auto originalPid = server.ownedProcessId();
        qputenv("HEADROOM_FIXTURE_MODE", "bad-nonce");
        QJsonObject failed;
        server.requestRestart(request(path), false, [&](const auto &value) { failed = value; });
        QTRY_VERIFY_WITH_TIMEOUT(!failed.isEmpty(), 15000);
        QCOMPARE(failed.value("ok").toBool(), false); QVERIFY(!server.ownsProcess());

        qunsetenv("HEADROOM_FIXTURE_MODE");
        QJsonObject other;
        server.requestRestart(request(dir.filePath("other.yaml")), false, [&](const auto &value) { other = value; });
        QCOMPARE(other.value("result").toString(), QString("not_owner")); QVERIFY(!server.ownsProcess());
        QJsonObject relaunched;
        server.requestRestart(request(path), false, [&](const auto &value) { relaunched = value; });
        QTRY_VERIFY_WITH_TIMEOUT(!relaunched.isEmpty(), 15000);
        QCOMPARE(relaunched.value("result").toString(), QString("restarted"));
        QVERIFY(server.ownsProcess()); QVERIFY(server.ownedProcessId() != originalPid);
    }
    void ownedRestart_data() {
        QTest::addColumn<QString>("scenario");
        for (const auto &name : {"restart", "canonical", "other", "unknown", "failed", "changed-config", "update-busy", "timeout"})
            QTest::newRow(name) << QString(name);
    }
    void ownedRestart() {
        QFETCH(QString, scenario);
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString path = dir.filePath("config.yaml");
        QFile config(path); QVERIFY(config.open(QIODevice::WriteOnly)); config.close();
        if (scenario != "unknown") qputenv("HEADROOM_FIXTURE_CONFIG_PATH", path.toUtf8());
        auto configured = options();
        if (scenario == "timeout") {
            configured.sessionHandshakeTimeoutMs = 90000;
            configured.restartTimeoutMs = 500;
        }
        ManagedServer server(configured); QSignalSpy ready(&server, &ManagedServer::available);
        QSignalSpy startFailed(&server, &ManagedServer::unavailable);
        server.configure("local", {}); server.ensureAvailable();
        QTRY_VERIFY2_WITH_TIMEOUT(ready.size() == 1, qPrintable(diagnosis(server, startFailed)), 15000);
        const auto originalPid = server.ownedProcessId(); QVERIFY(originalPid > 0);
        QString target = scenario == "other" ? dir.filePath("other.yaml") : path;
        if (scenario == "canonical") {
            target = dir.filePath("alias.yaml"); QVERIFY(QFile::link(path, target));
#ifdef Q_OS_WIN
            // QFile::link creates a shortcut on Windows, not a filesystem symlink.
            target = dir.filePath("./config.yaml");
#endif
        }
        if (scenario == "failed") qputenv("HEADROOM_FIXTURE_MODE", "bad-nonce");
        if (scenario == "timeout") qputenv("HEADROOM_FIXTURE_MODE", "identity-hang");
        if (scenario == "changed-config") qputenv("HEADROOM_FIXTURE_CONFIG_PATH", dir.filePath("other.yaml").toUtf8());
        QJsonObject response;
        QSignalSpy failed(&server, &ManagedServer::unavailable);
        server.requestRestart(request(target), scenario == "update-busy", [&](const auto &value) { response = value; });
        if (scenario != "other" && scenario != "unknown" && scenario != "update-busy") {
            QJsonObject concurrent;
            server.requestRestart(request(path), false, [&](const auto &value) { concurrent = value; });
            QCOMPARE(concurrent.value("result").toString(), QString("busy"));
        }
        QTRY_VERIFY_WITH_TIMEOUT(!response.isEmpty(), 15000);
        if (scenario == "update-busy") {
            QCOMPARE(response.value("result").toString(), QString("busy"));
            QCOMPARE(server.ownedProcessId(), originalPid);
        } else if (scenario == "other" || scenario == "unknown") {
            QCOMPARE(response.value("result").toString(), QString("other_config"));
            QCOMPARE(response.value("config_path").toString(), scenario == "unknown" ? QString() : path);
            QCOMPARE(server.ownedProcessId(), originalPid);
        } else if (scenario == "failed" || scenario == "changed-config" || scenario == "timeout") {
            QCOMPARE(response.value("ok").toBool(), false);
            QVERIFY(!response.value("error").toString().isEmpty());
            if (scenario == "timeout") {
                QVERIFY(!server.ownsProcess());
                QCOMPARE(server.state(), QString("failed"));
                QCOMPARE(failed.size(), 1);
                QCOMPARE(failed.first().at(1).toString(), QString("timeout"));
            }
        } else {
            QVERIFY2(response.value("ok").toBool(), QJsonDocument(response).toJson(QJsonDocument::Compact).constData());
            QCOMPARE(response.value("result").toString(), QString("restarted"));
            QCOMPARE(response.value("config_path").toString(), path);
            QVERIFY(server.ownedProcessId() > 0); QVERIFY(server.ownedProcessId() != originalPid);
        }
    }
    void leavingLocalModeAbortsActiveRestartImmediately() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString path = dir.filePath("config.yaml");
        QFile config(path); QVERIFY(config.open(QIODevice::WriteOnly)); config.close();
        qputenv("HEADROOM_FIXTURE_CONFIG_PATH", path.toUtf8());
        auto configured = options();
        configured.sessionHandshakeTimeoutMs = 90000;
        configured.restartTimeoutMs = 60000;
        ManagedServer server(configured);
        QSignalSpy ready(&server, &ManagedServer::available);
        server.configure("local", {}); server.ensureAvailable();
        QTRY_COMPARE_WITH_TIMEOUT(ready.size(), 1, 15000);
        QVERIFY(server.ownsProcess());

        qputenv("HEADROOM_FIXTURE_MODE", "identity-hang");
        QJsonObject response;
        server.requestRestart(request(path), false, [&](const auto &value) { response = value; });
        QVERIFY(response.isEmpty());
        server.configure("remote", {});
        QVERIFY(!response.isEmpty());
        QCOMPARE(response.value("ok").toBool(), false);
        QVERIFY(!response.value("error").toString().isEmpty());
        QCOMPARE(server.state(), QStringLiteral("remote"));
        QJsonObject followUp;
        server.requestRestart(request(path), false, [&](const auto &value) { followUp = value; });
        QCOMPARE(followUp.value("result").toString(), QStringLiteral("not_owner"));
    }
};

QTEST_GUILESS_MAIN(ServerRestartTest)
#include "test_serverrestart.moc"
