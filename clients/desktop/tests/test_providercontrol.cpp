#include "controller.h"
#include "http_assertions.h"
#include "providerfixture.h"
#include "usagefixture.h"
#include "statemachine_assertions.h"
#include <QFile>
#include <QSignalSpy>
#include <QTcpServer>
#include <QTcpSocket>
#include <QTemporaryDir>
#include <QTest>

namespace {
class ProviderServer final : public QTcpServer {
public:
    QJsonObject directory = TestProviders::directory();
    QJsonObject refusal;
    QByteArray saved = "confirmed";
    int directoryStatus = 200;
    QList<QByteArray> reads, edits;
    int usageReads = 0;

    ProviderServer() {
        connect(this, &QTcpServer::newConnection, this, [this] {
            while (auto socket = nextPendingConnection()) {
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
                const auto receive = [this, socket] {
                    const auto request = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", request);
                    const auto headersEnd = request.indexOf("\r\n\r\n") + 4;
                    if (headersEnd < 4 || socket->property("handled").toBool()) return;
                    const auto method = request.split(' ').value(0);
                    const auto path = request.split(' ').value(1);
                    const auto payload = QJsonDocument::fromJson(request.sliced(headersEnd)).object();
                    if (method == "PUT" && payload.isEmpty()) return;
                    socket->setProperty("handled", true);
                    QByteArray body;
                    int status = 200;
                    if (method == "GET" && path == "/api/v1/providers") {
                        reads.append(request);
                        status = directoryStatus;
                        body = TestProviders::json(status == 200 ? directory : refusal);
                    } else if (method == "PUT" && path.endsWith("/enabled")) {
                        edits.append(request);
                        const auto id = QString::fromLatin1(path).section('/', 4, 4);
                        if (!refusal.isEmpty()) {
                            status = 409;
                            body = TestProviders::json(refusal);
                        } else {
                            auto updated = QJsonDocument::fromJson(TestProviders::changed(id, request.sliced(headersEnd))).object();
                            updated["config_saved"] = QString::fromLatin1(saved);
                            body = TestProviders::json(updated);
                            setEntry(id, updated["provider"].toObject());
                        }
                    } else if (path == "/api/v1/health") {
                        body = R"({"status":"ok","version":"fixture","providers":[]})";
                    } else if (path == "/api/v1/usage") {
                        ++usageReads;
                        body = TestUsage::snapshot();
                    } else { status = 404; body = "{}"; }
                    socket->write("HTTP/1.1 " + QByteArray::number(status) + " Fixture\r\nContent-Type: application/json\r\nContent-Length: "
                        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                    socket->disconnectFromHost();
                };
                connect(socket, &QTcpSocket::readyRead, socket, receive);
                QMetaObject::invokeMethod(socket, receive, Qt::QueuedConnection);
            }
        });
    }

    void setEntry(const QString &id, const QJsonObject &patch) {
        auto entries = directory["providers"].toArray();
        for (qsizetype i = 0; i < entries.size(); ++i) {
            auto entry = entries[i].toObject();
            if (entry["id"] != id) continue;
            for (auto it = patch.begin(); it != patch.end(); ++it) entry[it.key()] = it.value();
            entries[i] = entry;
            directory["providers"] = entries;
            return;
        }
    }

    QString url() const { return QStringLiteral("http://127.0.0.1:%1").arg(serverPort()); }
};

QVariantMap entry(const Controller &controller, const QString &name) {
    for (const auto &value : controller.providerStatus()) {
        const auto row = value.toMap();
        if (row.value("provider_name") == name) return row;
    }
    return {};
}

// Serve the error variants over the same stdio framing as the SSH receiver.
int replyToProviderFrame(const QString &host) {
    QFile input, output;
    if (!input.open(stdin, QIODevice::ReadOnly) || !output.open(stdout, QIODevice::WriteOnly)) return 2;
    const auto frame = QJsonDocument::fromJson(input.readAll()).object();
    if (frame.value("schema").toInt() != 1) return 2;
    const auto method = frame.value("method").toString();
    const auto path = frame.value("path").toString();
    QByteArray body;
    int status = 200;
    if (method == "GET" && path == "/api/v1/usage") body = TestUsage::snapshot();
    else if (method == "GET" && path == "/api/v1/providers") {
        if (host == "bad-put") body = TestProviders::json(TestProviders::directory());
        else {
            status = 400;
            body = host == "bad-json" ? QByteArrayLiteral("not JSON") : QByteArrayLiteral(R"({"error":"different refusal"})");
        }
    } else if (method == "PUT" && path == "/api/v1/providers/cursor/enabled" && host == "bad-put") {
        status = 400;
        body = R"({"error":"different refusal"})";
    } else return 2;
    const auto reply = TestProviders::json({{"schema", 1}, {"status", status}, {"body", QString::fromLatin1(body.toBase64())}}) + '\n';
    return output.write(reply) == reply.size() && output.flush() ? 0 : 2;
}
}

class ProviderControlTest final : public QObject {
    Q_OBJECT
private slots:
    void init() { failOnStateMachineWarning(); }

    void directoryStatus_data() {
        QTest::addColumn<int>("status"); QTest::addColumn<QString>("code"); QTest::addColumn<QString>("capability");
        QTest::newRow("tokenless") << 200 << QString() << QString("supported");
        QTest::newRow("old-server") << 404 << QString() << QString("unsupported");
        QTest::newRow("method-not-allowed") << 405 << QString() << QString("unsupported");
        QTest::newRow("auth") << 401 << QString() << QString("unavailable");
        QTest::newRow("forbidden") << 403 << QString() << QString("unavailable");
        QTest::newRow("tls") << 403 << QString("tls_required") << QString("insecure");
    }
    void directoryStatus() {
        QFETCH(int, status); QFETCH(QString, code); QFETCH(QString, capability);
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directoryStatus = status; server.refusal = {{"code", code}};
        QTemporaryDir dir;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", server.url()}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), capability);
        QCOMPARE(server.reads.size(), 1);
        QVERIFY(!HttpAssertions::hasHeader(server.reads.first(), "Authorization"));
        QCOMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QCOMPARE(entry(controller, "Cursor")["can_toggle"].toBool(), status == 200);
        QCOMPARE(controller.providersHint().isEmpty(), status == 200);
    }

    void oldSshReceiverShowsRowsOnly() {
        QTemporaryDir dir;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(),
            SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 2000}, false);
        QVERIFY(controller.saveSettings({{"mode", "ssh"}, {"sshUrl", "ssh://provider-legacy"}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("unsupported"));
        QCOMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QCOMPARE(controller.providerStatus().size(), 1);
        QCOMPARE(entry(controller, "Cursor")["status"].toString(), QStringLiteral("connected"));
        QVERIFY(entry(controller, "Cursor")["id"].toString().isEmpty());
        QVERIFY(!entry(controller, "Cursor")["can_toggle"].toBool());
    }

    void otherSshProvider400sAreUnavailableWithoutHttpFallback_data() {
        QTest::addColumn<QString>("host"); QTest::addColumn<bool>("failPut");
        QTest::newRow("unreadable-directory") << QString("bad-json") << false;
        QTest::newRow("different-directory-error") << QString("bad-directory") << false;
        QTest::newRow("different-toggle-error") << QString("bad-put") << true;
    }
    void otherSshProvider400sAreUnavailableWithoutHttpFallback() {
        QFETCH(QString, host); QFETCH(bool, failPut);
        ProviderServer http; QVERIFY(http.listen(QHostAddress::LocalHost));
        QSignalSpy httpConnections(&http, &QTcpServer::newConnection);
        QTemporaryDir dir;
        SettingsService settings(dir.filePath("settings.json"), false);
        auto value = settings.value();
        value.url = http.url(); value.connectionMode = "ssh"; value.sshUrl = "ssh://" + host;
        QVERIFY(settings.save(value).isEmpty());
        Controller controller(settings.path(), nullptr, false, {}, TestUsage::disabledCredentials(),
            SshOptions{QCoreApplication::applicationFilePath(), 2000}, false);
        QCOMPARE(controller.settings()["url"].toString(), http.url());
        controller.refresh();
        if (failPut) {
            QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
            QVERIFY(controller.setProviderEnabled("cursor", false, {}).isEmpty());
        }
        QTRY_VERIFY(controller.providersCapability() != QStringLiteral("unknown")
            && controller.providersCapability() != QStringLiteral("supported"));
        QCOMPARE(controller.providersCapability(), QStringLiteral("unavailable"));
        QCOMPARE(entry(controller, "Cursor")["status"].toString(), QStringLiteral("connected"));
        QCOMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QTest::qWait(100);
        QVERIFY(httpConnections.isEmpty());
    }

    void attachedLocalDoesNotSendSavedRemoteToken() {
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(), {}, false);
        QVERIFY(controller.saveSettings({{"mode", "local"}, {"token", "synthetic-token"}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        for (int reads = 2; reads <= 4; ++reads) {
            controller.refresh();
            QTRY_COMPARE(server.usageReads, reads);
            QTRY_VERIFY(!controller.state()["loading"].toBool());
        }
        QTest::qWait(100);
        QCOMPARE(server.reads.size(), 1);
        controller.setProviderEnabled("cursor", false, {});
        QTRY_COMPARE(entry(controller, "Cursor")["status"].toString(), QStringLiteral("off"));
        for (const auto &request : server.reads + server.edits) QVERIFY(!HttpAssertions::hasHeader(request, "Authorization"));
        QCOMPARE(server.edits.size(), 1);
    }

    void connectFieldsFollowTheSelectedModeAndExtraAccount() {
        const auto payload = QJsonDocument(QJsonArray{
            QJsonObject{{"provider_name", "Cursor"}, {"account_presence", "absent"}, {"error", "Sign in"},
                {"is_success", false}, {"needs_reauth", true},
                {"auth", QJsonObject{{"state", "signed_out"}, {"sign_in_command", "cursor-agent login"},
                    {"sign_in_url", "https://cursor.com/login"}, {"checked", QJsonArray{
                        QJsonObject{{"kind", "browser"}, {"name", "Firefox"}, {"status", "signed_out"}}}}}}},
            QJsonObject{{"provider_name", "Claude (Work)"}, {"provider_type", "Claude"},
                {"account", QJsonObject{{"id", "work"}, {"label", "Work"}}}, {"error", "Sign in"},
                {"is_success", false}, {"needs_reauth", false}, {"auth", QJsonObject{{"state", "signed_out"},
                    {"sign_in_command", "CLAUDE_CONFIG_DIR=/fixture/work claude auth login"}}}}
        }).toJson(QJsonDocument::Compact);
        QTemporaryDir dir;
        SettingsService localSettings(dir.filePath("local.json"), false);
        auto settings = localSettings.value(); settings.connectionMode = "local";
        QVERIFY(localSettings.save(settings).isEmpty());
        ControllerFixture local(localSettings.path(), payload);
        local.refresh();
        QVERIFY(local.injectProviderDirectory(TestProviders::directory()));
        const auto cursor = entry(local, "Cursor");
        QCOMPARE(cursor["status"].toString(), QStringLiteral("not_found"));
        QCOMPARE(cursor["command"].toString(), QStringLiteral("cursor-agent login"));
        QCOMPARE(cursor["url"].toString(), QStringLiteral("https://cursor.com/login"));
        QCOMPARE(cursor["site"].toString(), QStringLiteral("cursor.com"));
        QCOMPARE(entry(local, "Claude (Work)")["command"].toString(),
            QStringLiteral("CLAUDE_CONFIG_DIR=/fixture/work claude auth login"));

        SettingsService remoteSettings(dir.filePath("remote.json"), false);
        settings.connectionMode = "remote"; settings.url = "https://fixture.invalid"; settings.shareBrowserSignIns = true;
        QVERIFY(remoteSettings.save(settings).isEmpty());
        ControllerFixture remote(remoteSettings.path(), payload);
        remote.refresh();
        const auto remoteCursor = entry(remote, "Cursor");
        QVERIFY(remoteCursor["url"].toString().isEmpty());
        QVERIFY(remoteCursor["connect_lines"].toStringList().contains(QStringLiteral("Run cursor-agent login on the server.")));
        QVERIFY(remoteCursor["connect_lines"].toStringList().contains(QStringLiteral("Or sign in to cursor.com in Firefox on the server.")));
    }

    void configurationNotes_data() {
        QTest::addColumn<QString>("code"); QTest::addColumn<QString>("fragment"); QTest::addColumn<bool>("canToggle");
        QTest::newRow("environment") << QString("locked_environment") << QString("USAGE_PROVIDER_CLAUDE_ENABLED") << false;
        QTest::newRow("unwritable") << QString("config_unwritable") << QString("permissions") << true;
        QTest::newRow("restart") << QString("restart_required") << QString("Restart the server") << true;
        QTest::newRow("armed") << QString("automatic_reset_armed") << QString("Claude card first") << true;
        QTest::newRow("unverified") << QString("automatic_reset_unverified") << QString("couldn't check") << true;
        QTest::newRow("busy") << QString("config_busy") << QString("being changed") << true;
        QTest::newRow("unconfirmed") << QString("unconfirmed") << QString("safely on disk") << true;
    }
    void configurationNotes() {
        QFETCH(QString, code); QFETCH(QString, fragment); QFETCH(bool, canToggle);
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        const bool success = code == "unconfirmed";
        if (success) server.saved = "unconfirmed";
        else server.refusal = {{"code", code}};
        QTemporaryDir dir;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", server.url()}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        controller.setProviderEnabled("claude", false, {});
        QVERIFY(entry(controller, "Claude")["busy"].toBool());
        const auto message = [&] {
            const auto row = entry(controller, "Claude");
            return row["toggle_note"].toString() + row["error"].toString();
        };
        if (code == "locked_environment") server.setEntry("claude", {{"locked_by", "environment"}});
        if (code == "config_unwritable") server.setEntry("claude", {{"locked_by", "config_unwritable"}});
        QTRY_VERIFY(message().contains(fragment));
        QTRY_COMPARE(server.reads.size(), 2);
        QCOMPARE(entry(controller, "Claude")["enabled"].toBool(), !success);
        QCOMPARE(entry(controller, "Claude")["can_toggle"].toBool(), canToggle);
        QVERIFY(!entry(controller, "Claude")["busy"].toBool());
        if (success) QTRY_COMPARE(server.usageReads, 2);
        else QCOMPARE(server.usageReads, 1);
        if (code == "config_unwritable") {
            server.refusal = {};
            controller.setProviderEnabled("claude", false, {});
            QTRY_COMPARE(server.edits.size(), 2);
            QTRY_COMPARE(entry(controller, "Claude")["status"].toString(), QStringLiteral("off"));
            QVERIFY(entry(controller, "Claude")["toggle_note"].toString().isEmpty());
        }
    }

    void termsMustMatchAndServerCanReplaceNotice() {
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QTemporaryDir dir;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", server.url()}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        QSignalSpy notices(&controller, &Controller::providerTermsRequired);
        controller.setProviderEnabled("muse", true, {});
        QCOMPARE(notices.size(), 1);
        QVERIFY(server.edits.isEmpty());
        server.refusal = {{"code", "terms_required"}, {"terms", TestProviders::terms("notice-two")}};
        server.setEntry("muse", {{"terms", TestProviders::terms("notice-two")}});
        controller.setProviderEnabled("muse", true, "notice-one");
        QTRY_COMPARE(notices.size(), 2);
        QCOMPARE(notices.last()[0].toString(), QStringLiteral("muse"));
        QCOMPARE(notices.last()[1].toMap()["text"].toString(), QStringLiteral("Updated notice"));
        QCOMPARE(entry(controller, "Muse")["terms"].toMap()["id"].toString(), QStringLiteral("notice-two"));
        QCOMPARE(server.edits.size(), 1);
        const auto request = server.edits.first();
        QVERIFY(HttpAssertions::hasHeader(request, "Content-Type", "application/json"));
        const auto payload = QJsonDocument::fromJson(request.sliced(request.indexOf("\r\n\r\n") + 4)).object();
        QCOMPARE(payload["enabled"], QJsonValue(true));
        QCOMPARE(payload["terms_accepted"], QJsonValue("notice-one"));
        QVERIFY(!entry(controller, "Muse")["enabled"].toBool());
    }

    void captureAndBusyResetNeverSendProviderRequests() {
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QTemporaryDir dir;
        Controller capture(dir.filePath("capture.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false, true);
        QVERIFY(capture.saveSettings({{"mode", "remote"}, {"url", server.url()}}).isEmpty());
        QTRY_COMPARE(capture.state()["status"].toString(), QStringLiteral("ready"));
        capture.requestProviderDirectory();
        capture.setProviderEnabled("claude", false, {});
        QTest::qWait(100);
        QCOMPARE(capture.providersCapability(), QStringLiteral("unknown"));
        QVERIFY(server.reads.isEmpty());

        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", server.url()}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        controller.m_resetBusy = true;
        controller.requestProviderDirectory();
        controller.setProviderEnabled("claude", false, {});
        QVERIFY(entry(controller, "Claude")["error"].toString().contains("Wait for the reset request"));
        QTest::qWait(100);
        QCOMPARE(server.reads.size(), 1);
        QVERIFY(server.edits.isEmpty());
    }
};

int main(int argc, char **argv) {
    QCoreApplication app(argc, argv);
    const auto args = app.arguments();
    const int separator = args.indexOf("--");
    if (separator >= 0 && args.size() == separator + 3 && args.last() == "usage-server --ssh-stdio")
        return replyToProviderFrame(args.at(separator + 1));
    ProviderControlTest test;
    return QTest::qExec(&test, argc, argv);
}
#include "test_providercontrol.moc"
