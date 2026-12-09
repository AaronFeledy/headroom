#include "controller.h"
#include "http_assertions.h"
#include "providerfixture.h"
#include "usagefixture.h"
#include "statemachine_assertions.h"
#include "tls_fixture.h"
#include "toolinstall.h"
#include <QDir>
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
    int usageReads = 0, refreshes = 0;
    // While set, a directory read waits for releaseDirectory().
    bool holdDirectory = false;
    QPointer<QTcpSocket> heldDirectory;
    // While set, a usage read waits for releaseUsage().
    bool holdUsage = false;
    QPointer<QTcpSocket> heldUsage;
    // The answer to the next refresh POSTs.
    int refreshStatus = 202;
    QByteArray refreshBody = R"({"status":"accepted","retry_after_seconds":1})";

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
                        if (holdDirectory) { heldDirectory = socket; return; }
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
                    } else if (method == "POST" && path == "/api/v1/usage/refresh") {
                        ++refreshes;
                        status = refreshStatus; body = refreshBody;
                    } else if (path == "/api/v1/health") {
                        body = R"({"status":"ok","version":"fixture","providers":[]})";
                    } else if (path == "/api/v1/usage") {
                        ++usageReads;
                        if (holdUsage) { heldUsage = socket; return; }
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
    void releaseUsage() {
        holdUsage = false;
        if (!heldUsage) return;
        const auto body = TestUsage::snapshot();
        heldUsage->write("HTTP/1.1 200 Fixture\r\nContent-Type: application/json\r\nContent-Length: "
            + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
        heldUsage->disconnectFromHost();
        heldUsage.clear();
    }
    // Answers the held read with the directory as it was when the read arrived.
    void releaseDirectory(const QJsonObject &answer) {
        if (!heldDirectory) return;
        const auto body = TestProviders::json(answer);
        heldDirectory->write("HTTP/1.1 200 Fixture\r\nContent-Type: application/json\r\nContent-Length: "
            + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
        heldDirectory->disconnectFromHost();
        heldDirectory.clear();
    }
};

QVariantMap entry(const Controller &controller, const QString &name) {
    for (const auto &value : controller.providerStatus()) {
        const auto row = value.toMap();
        if (row.value("provider_name") == name) return row;
    }
    return {};
}

QString hostPlatform() {
#if defined(Q_OS_WIN)
    return QStringLiteral("windows_amd64");
#elif defined(Q_OS_MACOS)
    return QStringLiteral("darwin_arm64");
#else
    return QStringLiteral("linux_amd64");
#endif
}

QString foreignPlatform() {
    return hostPlatform().startsWith("windows_") ? QStringLiteral("linux_amd64") : QStringLiteral("windows_amd64");
}

QJsonObject cliEntry(const QString &state, const QString &platform, const QString &installDir,
                     bool installable = true, bool command = true) {
    return {{"command", "agy"}, {"state", state},
        {"version", state == "managed" ? QJsonValue("1.5.26") : QJsonValue(QJsonValue::Null)},
        {"installable", installable}, {"platform", platform.isEmpty() ? QJsonValue(QJsonValue::Null) : QJsonValue(platform)},
        {"install_dir", installDir},
        {"install_command", command ? QJsonValue("headroom providers install antigravity") : QJsonValue(QJsonValue::Null)}};
}

QJsonObject cliDirectory(const QJsonObject &cli, bool enabled = true) {
    auto directory = TestProviders::directory();
    auto entries = directory["providers"].toArray();
    for (qsizetype i = 0; i < entries.size(); ++i) {
        auto entry = entries[i].toObject();
        if (entry["id"] != "antigravity") continue;
        entry["enabled"] = enabled;
        entry["cli"] = cli;
        entries[i] = entry;
    }
    directory["providers"] = entries;
    return directory;
}

bool writeFile(const QString &path, const QByteArray &bytes) {
    QFile file(path);
    return file.open(QIODevice::WriteOnly | QIODevice::Truncate) && file.write(bytes) == bytes.size();
}

int countLines(const QString &path, const QByteArray &prefix) {
    QFile file(path);
    if (!file.open(QIODevice::ReadOnly)) return 0;
    int count = 0;
    for (const auto &line : file.readAll().split('\n')) if (line.startsWith(prefix)) ++count;
    return count;
}

// The adjacent headroom-cli replaced by the scripted protocol fixture.
class Installer {
public:
    QTemporaryDir dir;
    bool open = true;
    std::unique_ptr<ToolInstallService> service;
    Installer() {
        QDir().mkpath(dir.filePath("bin"));
#ifdef Q_OS_WIN
        QFile::copy(QStringLiteral(TOOL_INSTALL_FIXTURE_PATH), dir.filePath("bin/headroom-cli.exe"));
#else
        QFile::copy(QStringLiteral(TOOL_INSTALL_FIXTURE_PATH), dir.filePath("bin/headroom-cli"));
#endif
        ToolInstallOptions options;
        options.applicationPath = dir.filePath("bin/headroom");
        options.gate = [this] { return open; };
        options.cancelGraceMs = 300;
        service = std::make_unique<ToolInstallService>(options);
        qputenv("HEADROOM_TOOL_FIXTURE_RECORD", record().toUtf8());
        qputenv("HEADROOM_TOOL_FIXTURE_RELEASE", dir.filePath("release").toUtf8());
    }
    ~Installer() { qunsetenv("HEADROOM_TOOL_FIXTURE_RECORD"); qunsetenv("HEADROOM_TOOL_FIXTURE_RELEASE"); }
    QString installDir(const QString &script) const { return QDir(dir.path()).filePath("tools/" + script); }
    QString record() const { return dir.filePath("record.jsonl"); }
    int runs() const { return countLines(record(), "{"); }
    void release() const { writeFile(dir.filePath("release"), "go"); }
};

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
    if (host == "record") {
        // A receiver that notes every provider request it answers.
        QFile record(qEnvironmentVariable("HEADROOM_PROVIDER_SSH_RECORD"));
        if (record.open(QIODevice::WriteOnly | QIODevice::Append)) record.write((method + ' ' + path + '\n').toUtf8());
        QFile directory(qEnvironmentVariable("HEADROOM_PROVIDER_SSH_DIRECTORY"));
        if (method == "GET" && path == "/api/v1/usage") body = TestUsage::snapshot();
        else if (method == "GET" && path == "/api/v1/providers")
            body = directory.open(QIODevice::ReadOnly) ? directory.readAll() : TestProviders::json(TestProviders::directory());
        else if (method == "POST" && path == "/api/v1/usage/refresh") { status = 202; body = R"({"status":"accepted"})"; }
        else return 2;
    } else if (method == "GET" && path == "/api/v1/usage") body = TestUsage::snapshot();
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

    void cliRowFollowsModeAndInstaller_data() {
        QTest::addColumn<QString>("mode"); QTest::addColumn<QString>("state"); QTest::addColumn<QString>("platform");
        QTest::addColumn<bool>("installable"); QTest::addColumn<bool>("command"); QTest::addColumn<bool>("gate");
        QTest::addColumn<bool>("enabled"); QTest::addColumn<QString>("step"); QTest::addColumn<QString>("note");
        QTest::addColumn<bool>("showsCommand");
        const QString here = "agy isn't installed on this computer.";
        const QString copy = "Using Headroom's copy of agy 1.5.26.";
        QTest::newRow("owned-missing") << "owned" << "missing" << "host" << true << true << true << true << "install" << here << false;
        QTest::newRow("owned-managed") << "owned" << "managed" << "host" << true << true << true << true << "update" << copy << false;
        QTest::newRow("attached-missing") << "attached" << "missing" << "host" << true << true << true << true << "install" << here << false;
        QTest::newRow("attached-not-installable") << "attached" << "missing" << "host" << false << false << true << true << "guide"
            << "agy isn't installed on this computer. Google doesn't publish it for this computer, so Headroom can't install it." << false;
        QTest::newRow("foreign-platform") << "attached" << "missing" << "foreign" << true << true << true << true << "guide"
            << "agy isn't installed on the computer running the server. To install Headroom's copy, run this there:" << true;
        QTest::newRow("foreign-platform-no-command") << "attached" << "missing" << "foreign" << true << false << true << true << "guide"
            << "agy isn't installed on the computer running the server." << false;
        QTest::newRow("installer-unavailable") << "attached" << "missing" << "host" << true << true << false << true << "guide"
            << "agy isn't installed on this computer. To install Headroom's copy, run this in a terminal:" << true;
        QTest::newRow("installer-unavailable-managed") << "attached" << "managed" << "host" << true << true << false << true << ""
            << copy << false;
        QTest::newRow("remote-missing") << "remote" << "missing" << "host" << true << true << true << true << "guide"
            << "agy isn't installed on the server. To install Headroom's copy, run this there:" << true;
        QTest::newRow("remote-managed") << "remote" << "managed" << "host" << true << true << true << true << ""
            << "Using Headroom's copy of agy 1.5.26 on the server." << false;
        QTest::newRow("ssh-missing-without-command") << "ssh" << "missing" << "host" << true << false << true << true << "guide"
            << "agy isn't installed on the server." << false;
        QTest::newRow("capture") << "capture" << "missing" << "host" << true << true << true << true << "guide"
            << "agy isn't installed on this computer. To install Headroom's copy, run this in a terminal:" << true;
        // A server without a published platform reports none; the bundled one is still on this computer.
        QTest::newRow("owned-no-platform") << "owned" << "missing" << "none" << false << false << true << true << "guide"
            << "agy isn't installed on this computer. Google doesn't publish it for this computer, so Headroom can't install it." << false;
        QTest::newRow("attached-no-platform") << "attached" << "missing" << "none" << false << false << true << true << "guide"
            << "agy isn't installed on the computer running the server." << false;
        QTest::newRow("present") << "attached" << "present" << "host" << true << true << true << true << "" << "" << false;
        QTest::newRow("provider-off") << "attached" << "missing" << "host" << true << true << true << false << "" << "" << false;
    }
    void cliRowFollowsModeAndInstaller() {
        QFETCH(QString, mode); QFETCH(QString, state); QFETCH(QString, platform); QFETCH(bool, installable);
        QFETCH(bool, command); QFETCH(bool, gate); QFETCH(bool, enabled); QFETCH(QString, step); QFETCH(QString, note);
        QFETCH(bool, showsCommand);
        QVERIFY(TlsFixture::selectNativeTestBackend());
        Installer installer;
        installer.open = gate;
        const auto installDir = installer.installDir("installed");
        const auto directory = cliDirectory(cliEntry(state, platform == "host" ? hostPlatform() : platform == "foreign" ? foreignPlatform() : QString(), installDir, installable, command), enabled);
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = directory;
        QTemporaryDir dir;
        const auto directoryFile = dir.filePath("directory.json");
        QVERIFY(writeFile(directoryFile, TestProviders::json(directory)));
        ManagedServerOptions options;
        options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        if (mode == "owned") {
            QTcpServer reservation; QVERIFY(reservation.listen(QHostAddress::LocalHost));
            options.localUrl = QUrl(QStringLiteral("http://127.0.0.1:%1/").arg(reservation.serverPort()));
            reservation.close();
            options.executablePath = QStringLiteral(MANAGED_FIXTURE_PATH);
            qputenv("HEADROOM_FIXTURE_MODE", "provider-control");
            qputenv("HEADROOM_FIXTURE_DIRECTORY_FILE", directoryFile.toUtf8());
        }
        qputenv("HEADROOM_PROVIDER_SSH_DIRECTORY", directoryFile.toUtf8());
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(),
            SshOptions{QCoreApplication::applicationFilePath(), 2000}, false, mode == "capture");
        controller.setToolInstaller(installer.service.get());
        const QVariantMap settings = mode == "remote" ? QVariantMap{{"mode", "remote"}, {"url", server.url()}}
            : mode == "ssh" ? QVariantMap{{"mode", "ssh"}, {"sshUrl", "ssh://record"}} : QVariantMap{{"mode", "local"}};
        QVERIFY(controller.saveSettings(settings).isEmpty());
        if (mode == "capture") QVERIFY(controller.acceptProviderDirectory(directory));
        else QTRY_COMPARE_WITH_TIMEOUT(controller.providersCapability(), QStringLiteral("supported"), 15000);
        if (mode == "owned") QVERIFY(controller.ownedServerProcessId() > 0);
        const auto row = entry(controller, "Antigravity");
        QCOMPARE(row["cli_step"].toString(), step);
        QCOMPARE(row["cli_note"].toString(), note);
        QCOMPARE(row["cli_command"].toString(), showsCommand ? QStringLiteral("headroom providers install antigravity") : QString());
        const QString rest = QStringLiteral("from storage.googleapis.com and keep a private copy in %1. Nothing else on this computer "
            "is changed, and agy is not added to your PATH.").arg(installDir);
        QCOMPARE(row["cli_consent"].toString(), step == "install"
            ? "Headroom can download Google's official Antigravity CLI (agy), about 320 MB, " + rest
            : step == "update" ? "Headroom will check Google for a newer Antigravity CLI (agy) and download it, about 320 MB, " + rest
            : QString());
        for (const auto &name : {"Claude", "Muse"}) QVERIFY(entry(controller, name)["cli_step"].toString().isEmpty());
        // Only an offered step opens consent.
        controller.requestProviderCliInstall("antigravity");
        const bool offered = step == "install" || step == "update";
        QCOMPARE(controller.providerCliInstall()["consent_id"].toString(), offered ? QStringLiteral("antigravity") : QString());
        controller.cancelProviderCliConsent();
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());
        QCOMPARE(installer.runs(), 0);
        for (const auto *name : {"HEADROOM_FIXTURE_MODE", "HEADROOM_FIXTURE_DIRECTORY_FILE", "HEADROOM_PROVIDER_SSH_DIRECTORY"})
            qunsetenv(name);
    }

    void completionFromAnEarlierConnectionIsIgnored() {
        QVERIFY(TlsFixture::selectNativeTestBackend());
        Installer installer;
        QTemporaryDir dir;
        const auto directoryFile = dir.filePath("directory.json");
        QVERIFY(writeFile(directoryFile, TestProviders::json(cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("wait"))))));
        const auto ownedRecord = dir.filePath("owned-record"), sshRecord = dir.filePath("ssh-record");
        QTcpServer reservation; QVERIFY(reservation.listen(QHostAddress::LocalHost));
        ManagedServerOptions options;
        options.localUrl = QUrl(QStringLiteral("http://127.0.0.1:%1/").arg(reservation.serverPort()));
        reservation.close();
        options.executablePath = QStringLiteral(MANAGED_FIXTURE_PATH);
        qputenv("HEADROOM_FIXTURE_MODE", "provider-control");
        qputenv("HEADROOM_FIXTURE_DIRECTORY_FILE", directoryFile.toUtf8());
        qputenv("HEADROOM_FIXTURE_RECORD", ownedRecord.toUtf8());
        qputenv("HEADROOM_PROVIDER_SSH_RECORD", sshRecord.toUtf8());
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(),
            SshOptions{QCoreApplication::applicationFilePath(), 2000}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE_WITH_TIMEOUT(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"), 15000);
        controller.requestProviderCliInstall("antigravity");
        controller.confirmProviderCliInstall();
        QCOMPARE(controller.providerCliInstall()["provider_id"].toString(), QStringLiteral("antigravity"));
        QTRY_COMPARE(controller.providerCliInstall()["status_text"].toString(), QStringLiteral("Downloading agy… 50 of 127 MB"));

        QVERIFY(controller.saveSettings({{"mode", "ssh"}, {"sshUrl", "ssh://record"}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        QCOMPARE(controller.providerCliInstall()["state"].toString(), QStringLiteral("idle"));
        QVERIFY(installer.service->running());
        const int ownedReads = countLines(ownedRecord, "GET /api/v1/providers "), sshReads = countLines(sshRecord, "GET /api/v1/providers");
        QSignalSpy finished(installer.service.get(), &ToolInstallService::finished);
        installer.release();
        QVERIFY(finished.wait(10000));
        QTest::qWait(300);
        QCOMPARE(countLines(ownedRecord, "GET /api/v1/providers "), ownedReads);
        QCOMPARE(countLines(sshRecord, "GET /api/v1/providers"), sshReads);
        QCOMPARE(countLines(ownedRecord, "POST /api/v1/usage/refresh") + countLines(sshRecord, "POST /api/v1/usage/refresh"), 0);
        QCOMPARE(installer.service->state(), QStringLiteral("idle"));
        QVERIFY(controller.providerCliInstall()["provider_id"].toString().isEmpty());
        for (const auto &value : controller.providerStatus()) QVERIFY(value.toMap()["cli_note"].toString().isEmpty());
        for (const auto *name : {"HEADROOM_FIXTURE_MODE", "HEADROOM_FIXTURE_DIRECTORY_FILE", "HEADROOM_FIXTURE_RECORD", "HEADROOM_PROVIDER_SSH_RECORD"})
            qunsetenv(name);
    }

    void busyNoteClearsWhenAnEarlierInstallFinishes() {
        Installer installer;
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("wait")));
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(),
            SshOptions{QCoreApplication::applicationFilePath(), 2000}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        controller.requestProviderCliInstall("antigravity");
        controller.confirmProviderCliInstall();
        QTRY_VERIFY(installer.service->running());

        // A later connection to the same server asks while the first install still runs.
        QVERIFY(controller.saveSettings({{"mode", "ssh"}, {"sshUrl", "ssh://record"}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        const QString busy = QStringLiteral("Another agy installation is running. Try again when it finishes.");
        controller.requestProviderCliInstall("antigravity");
        QCOMPARE(entry(controller, "Antigravity")["cli_note"].toString(), busy);

        QSignalSpy finished(installer.service.get(), &ToolInstallService::finished);
        installer.release();
        QVERIFY(finished.wait(10000));
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_note"].toString(), QStringLiteral("agy isn't installed on this computer."));
        QCOMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
    }

    void consentDoesNotSurviveAChangedConnection() {
        Installer installer;
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("installed")));
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(),
            SshOptions{QCoreApplication::applicationFilePath(), 2000}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        controller.requestProviderCliInstall("antigravity");
        QCOMPARE(controller.providerCliInstall()["consent_id"].toString(), QStringLiteral("antigravity"));
        QVERIFY(controller.saveSettings({{"mode", "ssh"}, {"sshUrl", "ssh://record"}}).isEmpty());
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());
        controller.confirmProviderCliInstall();
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        controller.confirmProviderCliInstall();
        QTest::qWait(100);
        QCOMPARE(installer.runs(), 0);
        QCOMPARE(installer.service->state(), QStringLiteral("idle"));
    }

    void consentDoesNotSurviveAChangedEntry() {
        Installer installer;
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("installed")));
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(), {}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        controller.requestProviderCliInstall("antigravity");
        server.directory = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("updated")));
        controller.requestProviderDirectory();
        QTRY_COMPARE(server.reads.size(), 2);
        QTRY_VERIFY(entry(controller, "Antigravity")["cli_consent"].toString().contains(installer.installDir("updated")));
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());
        controller.confirmProviderCliInstall();
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());
        QTest::qWait(100);
        QCOMPARE(installer.runs(), 0);
        QCOMPARE(installer.service->state(), QStringLiteral("idle"));
        controller.requestProviderCliInstall("antigravity");
        QCOMPARE(controller.providerCliInstall()["consent_id"].toString(), QStringLiteral("antigravity"));
        controller.m_cliConsent->installDir = installer.installDir("installed");
        controller.confirmProviderCliInstall();
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());
        QTest::qWait(100);
        QCOMPARE(installer.runs(), 0);
        controller.requestProviderCliInstall("antigravity");
        installer.open = false;
        controller.confirmProviderCliInstall();
        QTest::qWait(100);
        QCOMPARE(installer.runs(), 0);
    }

    void readSentBeforeTheInstallFinishedDoesNotDecideIt() {
        Installer installer;
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        const auto missing = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("wait")));
        server.directory = missing;
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(), {}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        QTRY_VERIFY(!controller.state()["loading"].toBool());
        QStringList notes;
        connect(&controller, &Controller::providerDirectoryChanged, this, [&] { notes << entry(controller, "Antigravity")["cli_note"].toString(); });
        controller.requestProviderCliInstall("antigravity");
        controller.confirmProviderCliInstall();
        QTRY_COMPARE(controller.providerCliInstall()["status_text"].toString(), QStringLiteral("Downloading agy… 50 of 127 MB"));
        // Settings opens while the helper runs: that read is answered from before the switch.
        server.holdDirectory = true;
        const auto reads = server.reads.size();
        controller.requestProviderDirectory();
        QTRY_COMPARE(server.reads.size(), reads + 1);
        QSignalSpy finished(installer.service.get(), &ToolInstallService::finished);
        installer.release();
        QVERIFY(finished.wait(10000));
        QCOMPARE(controller.providerCliInstall()["state"].toString(), QStringLiteral("succeeded"));
        QTest::qWait(100);
        QCOMPARE(server.reads.size(), reads + 1);
        server.holdDirectory = false;
        server.directory = cliDirectory(cliEntry("managed", hostPlatform(), installer.installDir("wait")));
        server.releaseDirectory(missing);
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("update"));
        QCOMPARE(entry(controller, "Antigravity")["cli_note"].toString(), QStringLiteral("Using Headroom's copy of agy 1.5.26."));
        QTest::qWait(200);
        QCOMPARE(server.reads.size(), reads + 2);
        QCOMPARE(server.refreshes, 1);
        for (const auto &note : notes) QVERIFY2(!note.contains("doesn't see it"), qPrintable(note));
    }

    void succeededInstallOwesOneRefresh_data() {
        QTest::addColumn<QString>("blocker");
        QTest::newRow("usage-in-flight") << "usage";
        QTest::newRow("rate-limited") << "limited";
        QTest::newRow("connection-changed") << "connection";
    }
    void succeededInstallOwesOneRefresh() {
        QFETCH(QString, blocker);
        Installer installer;
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        ProviderServer other; QVERIFY(other.listen(QHostAddress::LocalHost));
        server.directory = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("wait")));
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(), {}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        QTRY_VERIFY(!controller.state()["loading"].toBool());
        controller.requestProviderCliInstall("antigravity");
        controller.confirmProviderCliInstall();
        QTRY_COMPARE(controller.providerCliInstall()["status_text"].toString(), QStringLiteral("Downloading agy… 50 of 127 MB"));
        if (blocker == "limited") {
            server.refreshStatus = 429;
            server.refreshBody = R"({"error":"refresh rate limited","retry_after_seconds":2})";
            controller.requestRefresh();
            QTRY_COMPARE(server.refreshes, 1);
            QTRY_VERIFY(controller.refreshStatus()["retrySeconds"].toInt() > 0);
            QTRY_VERIFY(!controller.state()["loading"].toBool());
            server.refreshStatus = 202;
            server.refreshBody = R"({"status":"accepted","retry_after_seconds":1})";
        } else {
            server.holdUsage = true;
            const auto usageReads = server.usageReads;
            controller.refresh();
            QTRY_COMPARE(server.usageReads, usageReads + 1);
        }
        const int before = server.refreshes;
        QSignalSpy finished(installer.service.get(), &ToolInstallService::finished);
        installer.release();
        QVERIFY(finished.wait(10000));
        QCOMPARE(controller.providerCliInstall()["state"].toString(), QStringLiteral("succeeded"));
        QTest::qWait(200);
        // Nothing can be sent yet.
        QCOMPARE(server.refreshes, before);
        if (blocker == "connection") {
            QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", other.url()}}).isEmpty());
            server.releaseUsage();
            QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
            QTest::qWait(2500);
            QCOMPARE(server.refreshes, before);
            QCOMPARE(other.refreshes, 0);
            return;
        }
        server.releaseUsage();
        QTRY_COMPARE_WITH_TIMEOUT(server.refreshes, before + 1, 5000);
        QTest::qWait(2500);
        QCOMPARE(server.refreshes, before + 1);
    }

    void finishedInstallRechecksTheServer_data() {
        QTest::addColumn<QString>("script"); QTest::addColumn<QString>("state"); QTest::addColumn<int>("refreshes");
        QTest::newRow("succeeded") << "installed" << "succeeded" << 1;
        QTest::newRow("unconfirmed") << "no-terminal" << "unconfirmed" << 0;
        QTest::newRow("cancelled") << "failed-cancelled" << "cancelled" << 0;
        QTest::newRow("failed") << "failed-checksum_mismatch" << "failed" << 0;
    }
    void finishedInstallRechecksTheServer() {
        QFETCH(QString, script); QFETCH(QString, state); QFETCH(int, refreshes);
        Installer installer;
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir(script)));
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(), {}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        QTRY_VERIFY(!controller.state()["loading"].toBool());
        const auto reads = server.reads.size();
        QSignalSpy finished(installer.service.get(), &ToolInstallService::finished);
        controller.requestProviderCliInstall("antigravity");
        controller.confirmProviderCliInstall();
        QVERIFY(finished.wait(10000));
        QCOMPARE(controller.providerCliInstall()["state"].toString(), state);
        QTRY_COMPARE(server.reads.size(), reads + 1);
        QTest::qWait(200);
        QCOMPARE(server.reads.size(), reads + 1);
        QCOMPARE(server.refreshes, refreshes);
        QCOMPARE(installer.runs(), 1);
        // The server still reports agy missing after a success: say so on the row.
        QCOMPARE(entry(controller, "Antigravity")["cli_note"].toString(), state == "succeeded"
            ? QStringLiteral("agy was installed on this computer, but this server doesn't see it. It may be running somewhere else.")
            : QStringLiteral("agy isn't installed on this computer."));
        controller.dismissProviderCliInstall();
        QCOMPARE(controller.providerCliInstall()["state"].toString(), QStringLiteral("idle"));
        QCOMPARE(installer.service->state(), QStringLiteral("idle"));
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

    void cliConsentClearsOnToggleOffAndGateClose() {
        Installer installer;
        ProviderServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = cliDirectory(cliEntry("missing", hostPlatform(), installer.installDir("installed")));
        QTemporaryDir dir;
        ManagedServerOptions options; options.localUrl = QUrl(server.url());
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, TestUsage::disabledCredentials(), {}, false);
        controller.setToolInstaller(installer.service.get());
        QVERIFY(controller.saveSettings({{"mode", "local"}}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));

        controller.requestProviderCliInstall("antigravity");
        QCOMPARE(controller.providerCliInstall()["consent_id"].toString(), QStringLiteral("antigravity"));
        QSignalSpy providersSpy(&controller, &Controller::providersChanged);
        QSignalSpy directorySpy(&controller, &Controller::providerDirectoryChanged);
        QSignalSpy cliSpy(&controller, &Controller::providerCliInstallChanged);
        installer.open = false;
        controller.providerCliGateChanged();
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());
        QCOMPARE(providersSpy.size(), 0);
        QCOMPARE(directorySpy.size(), 1);
        QCOMPARE(cliSpy.size(), 1);

        installer.open = true;
        controller.providerCliGateChanged();
        controller.requestProviderCliInstall("antigravity");
        QCOMPARE(controller.providerCliInstall()["consent_id"].toString(), QStringLiteral("antigravity"));
        QVERIFY(controller.setProviderEnabled("antigravity", false, {}).isEmpty());
        QTRY_VERIFY(!entry(controller, "Antigravity")["enabled"].toBool());
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());

        QVERIFY(controller.setProviderEnabled("antigravity", true, {}).isEmpty());
        QTRY_COMPARE(entry(controller, "Antigravity")["cli_step"].toString(), QStringLiteral("install"));
        controller.requestProviderCliInstall("antigravity");
        QCOMPARE(controller.providerCliInstall()["consent_id"].toString(), QStringLiteral("antigravity"));
        controller.fail(QStringLiteral("Temporary outage"), QStringLiteral("network"));
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());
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
