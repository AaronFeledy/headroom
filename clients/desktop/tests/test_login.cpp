#include "tlsproof.h"
#include "logincopy.h"
#include "serverconnection.h"
#include "controller.h"
#include "tls_fixture.h"
#include "connect_proxy_fixture.h"
#include "usagefixture.h"
#include "http_assertions.h"
#include "providerfixture.h"
#include <QtTest>
#include "statemachine_assertions.h"
#include <QCryptographicHash>
#include <QMessageAuthenticationCode>
#include <QUrlQuery>
#include <QSslServer>
#include <QTemporaryDir>
#include <QScopeGuard>
#include <QSignalBlocker>
#include <tuple>

namespace {
void sendResponse(QTcpSocket *socket, const QByteArray &body, int status = 200) {
    socket->write("HTTP/1.1 " + QByteArray::number(status) + " Fixture\r\nContent-Type: application/json\r\nContent-Length: "
        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
    socket->disconnectFromHost();
}

QByteArray proofJson(const QByteArray &nonce, const QByteArray &token, const QSslCertificate &certificate) {
    const auto fingerprint = QCryptographicHash::hash(certificate.toDer(), QCryptographicHash::Sha256).toHex();
    const auto proof = QMessageAuthenticationCode::hash(QByteArrayLiteral("headroom-tls-proof-v1\n")
        + nonce.toLower() + '\n' + fingerprint, token, QCryptographicHash::Sha256).toHex();
    return QJsonDocument(QJsonObject{{"certificate_sha256", QString::fromLatin1(fingerprint)},
        {"proof", QString::fromLatin1(proof)}}).toJson(QJsonDocument::Compact);
}
QVariantMap provider(const QString &state = QStringLiteral("expired"), const QString &kind = QStringLiteral("cli"),
                     const QString &name = QStringLiteral("cursor-agent")) {
    return {{"provider_name", "Cursor"}, {"error", "Synthetic error"}, {"auth", QVariantMap{{"state", state},
        {"source", QVariantMap{{"kind", kind}, {"name", name}}}, {"checked", QVariantList{}}}}};
}
class ProofServer : public QSslServer {
public:
    QList<QByteArray> requests;
    QByteArray token = "synthetic-token";
    bool invalidProof = false;
    bool holdUsage = false;
    QPointer<QTcpSocket> heldUsage;
    explicit ProofServer(bool replacement = false) {
        TlsFixture::configure(*this, replacement);
        connect(this, &QTcpServer::pendingConnectionAvailable, this, [this] {
            while (hasPendingConnections()) {
                auto socket = nextPendingConnection();
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
                const auto read = [this, socket] {
                    const auto bytes = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", bytes);
                    if (!bytes.contains("\r\n\r\n") || socket->property("handled").toBool()) return;
                    socket->setProperty("handled", true); requests.append(bytes);
                    const QUrl url(QStringLiteral("https://fixture") + QString::fromLatin1(bytes.split(' ')[1]));
                    QByteArray body;
                    if (url.path().endsWith(QStringLiteral("tls/proof"))) {
                        const auto nonce = QUrlQuery(url).queryItemValue(QStringLiteral("nonce")).toLatin1();
                        body = proofJson(nonce, invalidProof ? QByteArrayLiteral("wrong-token") : token, sslConfiguration().localCertificate());
                    } else if (url.path().endsWith(QStringLiteral("/api/v1/providers"))) {
                        body = TestProviders::json(TestProviders::directory());
                    } else {
                        if (holdUsage && url.path().endsWith(QStringLiteral("/api/v1/usage"))) {
                            heldUsage = socket;
                            return;
                        }
                        body = TestUsage::snapshot();
                    }
                    sendResponse(socket, body);
                };
                connect(socket, &QTcpSocket::readyRead, socket, read);
                QMetaObject::invokeMethod(socket, read, Qt::QueuedConnection);
            }
        });
    }
    QString url(const QString &scheme = QStringLiteral("https")) const {
        return QStringLiteral("%1://headroom-proxy-fixture.invalid:%2/base").arg(scheme).arg(serverPort());
    }
    QList<QByteArray> usageAndProofRequests() const {
        auto result = requests;
        result.removeIf([](const auto &request) { return request.startsWith("GET /base/api/v1/providers "); });
        return result;
    }
};
}

class LoginTest : public QObject {
    Q_OBJECT
private slots:
    void init() {
        failOnStateMachineWarning();
    }
    void initTestCase() {
        failOnStateMachineWarning();
        QVERIFY(TlsFixture::selectNativeTestBackend());
    }
    void commandlessAccountExplainsSignInFailure() {
        auto row = provider("signed_out", "cli", "Claude");
        row["provider_name"] = "Claude (Work)";
        row["account"] = QVariantMap{{"id", "work"}, {"label", "Work"}};
        const QString explanation = "The macOS Keychain is locked. Unlock it so Headroom can read your Claude Code sign-in.";
        const QString first = "Headroom couldn't find a Claude (Work) sign-in.";
        row["error"] = explanation;
        auto auth = row["auth"].toMap();
        for (const auto &command : {QVariant(), QVariant(QString())}) {
            auth["sign_in_command"] = command; row["auth"] = auth;
            const auto copy = LoginCopy::compose(row, "local", "disabled");
            QCOMPARE(copy["lines"].toStringList(), (QStringList{first, explanation}));
            QVERIFY(copy["command"].toString().isEmpty());
        }
        for (const auto &error : {QString(), first, QString("Bad\nexplanation"), QString(201, 'x')}) {
            row["error"] = error;
            QCOMPARE(LoginCopy::compose(row, "local", "disabled")["lines"].toStringList(), QStringList{first});
        }
        auto expired = provider("expired", "cli", "Claude");
        expired["provider_name"] = "Claude (Work)"; expired["error"] = "AUTH_EXPIRED";
        auto expiredAuth = expired["auth"].toMap(); expiredAuth["sign_in_command"] = QVariant(); expired["auth"] = expiredAuth;
        QCOMPARE(LoginCopy::compose(expired, "local", "disabled")["lines"].toStringList(),
            (QStringList{"Your Claude login on this computer expired."}));
        row["provider_name"] = "Claude"; row["account"] = QVariant(); row["error"] = explanation;
        auth["state"] = "signed_out"; auth["sign_in_command"] = "claude auth login"; row["auth"] = auth;
        QCOMPARE(LoginCopy::compose(row, "local", "disabled")["lines"].toStringList(),
            (QStringList{"Headroom couldn't find a Claude sign-in.", "Run claude auth login on this computer."}));
    }
    void keychainNotes_data() {
        QTest::addColumn<QString>("state"); QTest::addColumn<QString>("status");
        QTest::addColumn<QString>("command"); QTest::addColumn<QStringList>("expected");
        QTest::newRow("locked") << QString("signed_out") << QString("locked") << QString()
            << (QStringList{"Headroom couldn't find a Claude sign-in.",
                "Unlock the macOS Keychain so Headroom can read the Claude Code sign-in."});
        QTest::newRow("unreadable") << QString("signed_out") << QString("unreadable") << QString("claude auth login")
            << (QStringList{"Headroom couldn't find a Claude sign-in.", "Run claude auth login on this computer.",
                "Headroom couldn't read the Claude Code sign-in from the macOS Keychain."});
        QTest::newRow("expired") << QString("expired") << QString("expired") << QString("claude auth login")
            << (QStringList{"Your Claude Code login on this computer expired.", "Run claude auth login on this computer.",
                "Claude Code renews this Keychain sign-in when it runs, so using Claude Code once also works."});
    }
    void keychainNotes() {
        QFETCH(QString, state); QFETCH(QString, status); QFETCH(QString, command); QFETCH(QStringList, expected);
        auto row = provider(state, "cli", "Claude Code"); row["provider_name"] = "Claude";
        auto auth = row["auth"].toMap(); auth["sign_in_command"] = command;
        auth["checked"] = QVariantList{QVariantMap{{"kind", "keychain"}, {"name", "Claude Code"}, {"status", status}},
            QVariantMap{{"kind", "cli"}, {"name", "Claude Code"}, {"status", status}}}; row["auth"] = auth;
        const auto copy = LoginCopy::compose(row, "local", "disabled");
        QCOMPARE(copy["lines"].toStringList(), expected);
        QCOMPARE(copy["command"].toString(), command);
    }
    void helperNotesKeepCommandlessExplanation() {
        auto row = provider("signed_out", "cli", "Claude Code"); row["provider_name"] = "Claude";
        auto auth = row["auth"].toMap();
        auth["checked"] = QVariantList{QVariantMap{{"kind", "keychain"}, {"name", "Claude Code"}, {"status", "signed_out"}}};
        row["auth"] = auth;
        const QVariantList helper{QVariantMap{{"name", "Firefox"}, {"status", "unreadable"}}};
        QCOMPARE(LoginCopy::compose(row, "local", "disabled", helper)["lines"].toStringList(),
            (QStringList{"Headroom couldn't find a Claude sign-in.", "Headroom couldn't read Firefox.", "Synthetic error"}));
    }
    void openCodeGoSignInCopy() {
        auto row = provider("signed_out", "cli", "OpenCode Go CLI"); row["provider_name"] = "OpenCodeGo";
        row["error"] = "OpenCode's database could not be read. Will retry.";
        auto auth = row["auth"].toMap(); auth["sign_in_command"] = "opencode auth login"; row["auth"] = auth;
        QCOMPARE(LoginCopy::compose(row, "local", "disabled")["lines"].toStringList(),
            (QStringList{"Headroom couldn't find an OpenCode Go sign-in.", "Run opencode auth login on this computer."}));
        auth["sign_in_command"] = QVariant(); row["auth"] = auth;
        QCOMPARE(LoginCopy::compose(row, "local", "disabled")["lines"].toStringList(),
            (QStringList{"Headroom couldn't find an OpenCode Go sign-in.", "OpenCode's database could not be read. Will retry."}));
    }
    void cliProviderSignInCopy() {
        for (const auto &[name, command, expected] : {
                std::tuple{"MuseCode", "muse", "Headroom couldn't find a Muse Code sign-in."},
                std::tuple{"Antigravity", "agy", "Headroom couldn't find an Antigravity sign-in."}}) {
            auto row = provider("signed_out", "cli", name); row["provider_name"] = name;
            auto auth = row["auth"].toMap(); auth["sign_in_command"] = command; row["auth"] = auth;
            QCOMPARE(LoginCopy::compose(row, "local", "disabled")["lines"].toStringList(),
                (QStringList{expected, QString("Run %1 on this computer.").arg(command)}));
        }
    }
    void museBrowserSignInCopy() {
        auto row = provider("signed_out", "browser", "Firefox"); row["provider_name"] = "Muse"; row["error"] = "Sign in at muse.ai.";
        auto auth = row["auth"].toMap(); auth["source"] = QVariant(); auth["sign_in_url"] = "https://muse.ai"; row["auth"] = auth;
        auto copy = LoginCopy::compose(row, "local", "available");
        QCOMPARE(copy["lines"].toStringList(), (QStringList{"Headroom couldn't find a Muse sign-in.",
            "Or sign in to muse.ai in your browser.", "Sign in at muse.ai."}));
        QCOMPARE(copy["url"].toString(), QStringLiteral("https://muse.ai"));
        QCOMPARE(copy["site"].toString(), QStringLiteral("muse.ai"));
        QVERIFY(copy["command"].toString().isEmpty());
        copy = LoginCopy::compose(row, "ssh", "available");
        QCOMPARE(copy["lines"].toStringList()[1], QStringLiteral("Or sign in to muse.ai in a browser on this computer. Headroom shares it with the server."));
        row = provider("expired", "browser", "Firefox"); row["provider_name"] = "Muse";
        QCOMPARE(LoginCopy::compose(row, "remote", "available")["lines"].toStringList().first(),
            QStringLiteral("Your Firefox sign-in to muse.ai on the server expired."));
        QCOMPARE(LoginCopy::compose(provider("expired", "browser", "Firefox"), "remote", "available")["site"].toString(), QStringLiteral("cursor.com"));
    }
    void proofVerification() {
        const QByteArray nonce(64, 'a'), token("synthetic-token");
        const auto certificate = TlsFixture::certificate();
        const auto valid = proofJson(nonce, token, certificate);
        QVERIFY(TlsProof::verify(valid, nonce, token, certificate).verified());
        QVERIFY(TlsProof::verify(valid, nonce.toUpper(), token, certificate).verified());
        QCOMPARE(TlsProof::verify(valid, nonce, "wrong", certificate).failure, TlsProof::Failure::InvalidProof);
        QCOMPARE(TlsProof::verify(valid, nonce, token, TlsFixture::replacementCertificate()).failure, TlsProof::Failure::FingerprintMismatch);
        for (const auto &malformed : {QByteArray("not-json"), QByteArray("[]"), QByteArray("{}"), QByteArray("{\"proof\":42}")})
            QCOMPARE(TlsProof::verify(malformed, nonce, token, certificate).failure, TlsProof::Failure::MalformedResponse);
        QCOMPARE(TlsProof::verify(valid, "bad", token, certificate).failure, TlsProof::Failure::InvalidInput);
    }
    void upgradeDecisions() {
        const QUrl http(QStringLiteral("http://example.test/base"));
        QCOMPARE(TlsProof::upgradeUrl(http).toString(), QStringLiteral("https://example.test:80/base"));
        QCOMPARE(TlsProof::upgradeUrl(QUrl("http://example.test:7823")).port(), 7823);
        QVERIFY(TlsProof::shouldUpgrade(http, true, 10, 0));
        QVERIFY(!TlsProof::shouldUpgrade(http, false, 10, 0));
        QVERIFY(!TlsProof::shouldUpgrade(QUrl("https://example.test"), true, 10, 0));
        QVERIFY(!TlsProof::shouldUpgrade(http, true, 6 * 3600 - 1, 6 * 3600));
        QVERIFY(TlsProof::shouldUpgrade(http, true, 6 * 3600, 6 * 3600));
    }
    void remotePinConfiguration() {
        QNetworkRequest request(QUrl("https://example.test"));
        const auto certificate = TlsFixture::certificate();
        ServerTransport::secureRequest(request, certificate, true);
        const auto configuration = request.sslConfiguration();
        QCOMPARE(configuration.caCertificates(), QList<QSslCertificate>{certificate});
        QCOMPARE(configuration.peerVerifyMode(), QSslSocket::VerifyPeer);
        QCOMPARE(configuration.peerVerifyDepth(), 1);
        QCOMPARE(request.peerVerifyName(), QStringLiteral("localhost"));
        QNetworkRequest local(QUrl("https://127.0.0.1"));
        ServerTransport::secureRequest(local, certificate);
        QVERIFY(local.peerVerifyName().isEmpty());
        ServerTransport::secureRequest(local, certificate, true);
        QCOMPARE(local.peerVerifyName(), QStringLiteral("127.0.0.1"));
    }
    void failedUpgradeStaysHttpAndBacksOff() {
        QTcpServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        int proofs = 0, usage = 0;
        connect(&server, &QTcpServer::newConnection, this, [&] {
            auto socket = server.nextPendingConnection();
            connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                const auto bytes = socket->readAll();
                if (!bytes.isEmpty() && bytes[0] == char(0x16)) { ++proofs; socket->disconnectFromHost(); return; }
                if (!bytes.contains("\r\n\r\n")) return;
                if (bytes.startsWith("GET /api/v1/usage ")) ++usage;
                const auto body = TestUsage::snapshot();
                socket->write("HTTP/1.1 200 OK\r\nContent-Length: " + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                socket->disconnectFromHost();
            });
        });
        QTemporaryDir dir; Controller controller(dir.filePath("settings.json"), nullptr, false, {}, {}, {}, false);
        const auto url = QStringLiteral("http://127.0.0.1:%1").arg(server.serverPort());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", url}, {"token", "synthetic-token"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_VERIFY2(controller.state()["status"].toString() == QStringLiteral("ready"), qPrintable(controller.diagnosticText()));
        QCOMPARE(proofs, 1); QCOMPARE(usage, 1); QCOMPARE(controller.backendUrl(), url);
        QVERIFY(!controller.remoteVerificationPending());
        controller.refresh(); QTRY_COMPARE(usage, 2); QTRY_VERIFY(!controller.state()["loading"].toBool()); QCOMPARE(proofs, 1);
        // Re-saving unchanged connection settings while Ready neither reconnects nor resets the proof backoff.
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", url}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QCOMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QCOMPARE(usage, 2); QCOMPARE(proofs, 1);
        controller.refresh(); QTRY_COMPARE(usage, 3); QTRY_VERIFY(!controller.state()["loading"].toBool()); QCOMPARE(proofs, 1);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", url}, {"token", "synthetic-token2"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(usage, 4); QCOMPARE(proofs, 2);
    }
    void providerRequestsWaitForProofAndNeverUseTokenOnPlainHttp_data() {
        QTest::addColumn<int>("usageStatus");
        QTest::newRow("fallback-success") << 200;
        QTest::newRow("fallback-failure") << 503;
    }
    void providerRequestsWaitForProofAndNeverUseTokenOnPlainHttp() {
        QFETCH(int, usageStatus);
        QTcpServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QPointer<QTcpSocket> proof;
        QList<QByteArray> plainRequests;
        connect(&server, &QTcpServer::newConnection, this, [&] {
            auto socket = server.nextPendingConnection();
            connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                const auto bytes = socket->property("request").toByteArray() + socket->readAll();
                socket->setProperty("request", bytes);
                if (bytes.startsWith(char(0x16))) { proof = socket; return; }
                if (!bytes.contains("\r\n\r\n") || socket->property("handled").toBool()) return;
                socket->setProperty("handled", true);
                plainRequests.append(bytes);
                sendResponse(socket, TestUsage::snapshot(), usageStatus);
            });
        });
        QTemporaryDir dir;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        const auto url = QStringLiteral("http://127.0.0.1:%1").arg(server.serverPort());
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", url}, {"token", "synthetic-token"}}).isEmpty());
        QTRY_VERIFY(proof);
        QVERIFY(controller.remoteVerificationPending());
        controller.requestProviderDirectory();
        QVERIFY(!controller.setProviderEnabled("cursor", false, {}).isEmpty());
        QTest::qWait(100);
        QVERIFY(plainRequests.isEmpty());
        proof->disconnectFromHost();
        QTRY_COMPARE(controller.state().value("status").toString(),
            usageStatus == 200 ? QStringLiteral("ready") : QStringLiteral("offline"));
        QCOMPARE(controller.providersCapability(), QStringLiteral("insecure"));
        QVERIFY(!controller.providersHint().isEmpty());
        QCOMPARE(plainRequests.size(), 1);
        QVERIFY(plainRequests[0].startsWith("GET /api/v1/usage "));
        controller.requestProviderDirectory();
        QCOMPARE(controller.setProviderEnabled("cursor", false, {}), controller.providersHint());
        controller.refresh();
        QTRY_COMPARE(plainRequests.size(), 2);
        QVERIFY(plainRequests[1].startsWith("GET /api/v1/usage "));
        QVERIFY(HttpAssertions::hasHeader(plainRequests[1], "Authorization", "Bearer synthetic-token"));
    }

    void tokenlessHttpRejectsAnOtherwiseEligiblePutUntilReady() {
        QTcpServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QList<QByteArray> directory, edits;
        bool holdUsage = false;
        int usageStatus = 200;
        QPointer<QTcpSocket> heldUsage;
        connect(&server, &QTcpServer::newConnection, this, [&] {
            auto socket = server.nextPendingConnection();
            connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            const auto read = [&, socket] {
                const auto bytes = socket->property("request").toByteArray() + socket->readAll();
                socket->setProperty("request", bytes);
                if (!bytes.contains("\r\n\r\n") || socket->property("handled").toBool()) return;
                socket->setProperty("handled", true);
                const bool providers = bytes.startsWith("GET /api/v1/providers ");
                if (providers) directory.append(bytes);
                if (bytes.startsWith("PUT /api/v1/providers/")) edits.append(bytes);
                if (holdUsage && bytes.startsWith("GET /api/v1/usage ")) { heldUsage = socket; return; }
                sendResponse(socket, providers ? TestProviders::json(TestProviders::directory()) : TestUsage::snapshot(),
                    providers ? 200 : usageStatus);
            };
            connect(socket, &QTcpSocket::readyRead, socket, read);
            QMetaObject::invokeMethod(socket, read, Qt::QueuedConnection);
        });
        QTemporaryDir dir;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        const auto url = QStringLiteral("http://127.0.0.1:%1").arg(server.serverPort());
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", url}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        QCOMPARE(directory.size(), 1);
        QVERIFY(!HttpAssertions::hasHeader(directory.first(), "Authorization"));

        // Drop out of Ready first; a preference-only save while Ready stays Ready,
        // while saving from Offline re-enters Connecting with the directory still loaded.
        usageStatus = 503;
        controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("offline"));
        usageStatus = 200;
        holdUsage = true;
        QVERIFY(controller.saveSettings({{"interval", 120}}).isEmpty());
        QTRY_VERIFY(heldUsage);
        QCOMPARE(controller.state()["status"].toString(), QStringLiteral("connecting"));
        QCOMPARE(controller.providersCapability(), QStringLiteral("supported"));
        const auto cursor = controller.providerStatus().at(2).toMap();
        QCOMPARE(cursor["id"].toString(), QStringLiteral("cursor"));
        QVERIFY(cursor["enabled"].toBool());
        QVERIFY(cursor["can_toggle"].toBool());
        const auto refusal = controller.setProviderEnabled("cursor", false, {});
        QTest::qWait(100);
        QVERIFY(edits.isEmpty());
        QVERIFY(!refusal.isEmpty());

        holdUsage = false;
        sendResponse(heldUsage, TestUsage::snapshot());
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QVERIFY(!controller.providerStatus().at(2).toMap()["error"].toString().isEmpty());
        controller.requestProviderDirectory();
        QVERIFY(controller.providerStatus().at(2).toMap()["error"].toString().isEmpty());
        QVERIFY(controller.setProviderEnabled("cursor", false, {}).isEmpty());
        QTRY_COMPARE(edits.size(), 1);
        QVERIFY(!HttpAssertions::hasHeader(edits.first(), "Authorization"));
    }
    void upgradeAndUntrustedHttps_data() {
        QTest::addColumn<QString>("scheme");
        QTest::newRow("upgrade") << QStringLiteral("http");
        QTest::newRow("self-signed-https") << QStringLiteral("https");
    }
    void systemTrustedHttpsNeedsNoProofOrPin() {
        const auto original = QSslConfiguration::defaultConfiguration();
        const auto restore = qScopeGuard([original] { QSslConfiguration::setDefaultConfiguration(original); });
        auto trusted = original; trusted.setCaCertificates({TlsFixture::certificate()});
        QSslConfiguration::setDefaultConfiguration(trusted);
        ProofServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QUrl url(server.url()); url.setHost(QStringLiteral("127.0.0.1"));
        QTemporaryDir dir; SettingsService settings(dir.filePath("settings.json"), false);
        auto value = settings.value(); value.connectionMode = "remote"; value.url = url.toString(); value.token = QString::fromUtf8(server.token);
        QVERIFY(settings.save(value).isEmpty());
        Controller controller(settings.path(), nullptr, false, {}, {}, {}, false); controller.refresh();
        QTRY_VERIFY2(controller.state()["status"].toString() == QStringLiteral("ready"), qPrintable(controller.diagnosticText()));
        QCOMPARE(server.usageAndProofRequests().size(), 1); QVERIFY(server.requests.first().startsWith("GET /base/api/v1/usage "));
        QVERIFY(HttpAssertions::hasHeader(server.requests.first(), "Authorization", "Bearer synthetic-token"));
        QVERIFY(controller.backendCertificate().isNull());
        QCOMPARE(controller.settings()["connectionStatus"].toString(), QStringLiteral("Encrypted."));
    }
    void upgradeAndUntrustedHttps() {
        QFETCH(QString, scheme);
        ProofServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.holdUsage = true;
        ConnectProxyFixture proxy(server.serverPort()); QVERIFY(proxy.listen(QHostAddress::LocalHost));
        const auto previousProxy = QNetworkProxy::applicationProxy();
        const auto restoreProxy = qScopeGuard([previousProxy] { QNetworkProxy::setApplicationProxy(previousProxy); });
        QNetworkProxy::setApplicationProxy(proxy.proxy());
        QTemporaryDir dir; SettingsService settings(dir.filePath("settings.json"), false);
        auto value = settings.value(); value.connectionMode = "remote"; value.url = server.url(scheme); value.token = QString::fromUtf8(server.token);
        QVERIFY(settings.save(value).isEmpty());
        Controller controller(settings.path(), nullptr, false, {}, {}, {}, false);
        QCOMPARE(controller.remoteVerificationPending(), scheme == QStringLiteral("http"));
        controller.requestProviderDirectory();
        controller.refresh();
        QTRY_VERIFY(server.heldUsage);
        controller.requestProviderDirectory();
        QTest::qWait(100);
        QCOMPARE(server.requests.size(), 2);
        QCOMPARE(controller.providersCapability(), QStringLiteral("unknown"));
        QVERIFY(controller.state()["status"].toString() != QStringLiteral("ready"));
        sendResponse(server.heldUsage, TestUsage::snapshot());
        QTRY_VERIFY2(controller.state()["status"].toString() == QStringLiteral("ready"), qPrintable(controller.diagnosticText()));
        QVERIFY(!controller.remoteVerificationPending());
        QCOMPARE(server.usageAndProofRequests().size(), 2);
        QVERIFY(server.requests[0].startsWith("GET /base/api/v1/tls/proof?nonce="));
        QVERIFY(!HttpAssertions::hasHeader(server.requests[0], "Authorization"));
        QVERIFY(HttpAssertions::hasHeader(server.requests[1], "Authorization", "Bearer synthetic-token"));
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        QCOMPARE(server.requests.size(), 3);
        QVERIFY(server.requests[2].startsWith("GET /base/api/v1/providers "));
        QVERIFY(HttpAssertions::hasHeader(server.requests[2], "Authorization", "Bearer synthetic-token"));
        QCOMPARE(controller.backendCertificate().toDer(), TlsFixture::certificate().toDer());
        QCOMPARE(QUrl(controller.backendUrl()).scheme(), QStringLiteral("https"));
        SettingsService saved(settings.path(), false); QVERIFY(!saved.value().remoteCertificate.isEmpty());
        if (scheme == QStringLiteral("http")) QVERIFY(controller.diagnosticText().contains(QStringLiteral("Connection upgraded to HTTPS.")));
    }
    void rotationVerifiedOrFailsClosed_data() {
        QTest::addColumn<bool>("valid"); QTest::newRow("verified") << true; QTest::newRow("wrong-token") << false;
    }
    void rotationVerifiedOrFailsClosed() {
        QFETCH(bool, valid);
        ProofServer server(true); server.invalidProof = !valid; QVERIFY(server.listen(QHostAddress::LocalHost));
        ConnectProxyFixture proxy(server.serverPort()); QVERIFY(proxy.listen(QHostAddress::LocalHost));
        const auto previousProxy = QNetworkProxy::applicationProxy();
        const auto restoreProxy = qScopeGuard([previousProxy] { QNetworkProxy::setApplicationProxy(previousProxy); });
        QNetworkProxy::setApplicationProxy(proxy.proxy());
        QTemporaryDir dir; SettingsService settings(dir.filePath("settings.json"), false);
        auto value = settings.value(); value.connectionMode = "remote"; value.url = server.url(); value.token = QString::fromUtf8(server.token);
        QVERIFY(settings.save(value).isEmpty()); value.remoteCertificate = QString::fromUtf8(TlsFixture::certificate().toPem());
        QVERIFY(settings.save(value).isEmpty());
        Controller controller(settings.path(), nullptr, false, {}, {}, {}, false); controller.refresh();
        QTRY_VERIFY2(controller.state()["status"].toString() == (valid ? QStringLiteral("ready") : QStringLiteral("offline")), qPrintable(controller.diagnosticText()));
        QCOMPARE(server.usageAndProofRequests().size(), valid ? 2 : 1);
        QVERIFY(!HttpAssertions::hasHeader(server.requests.first(), "Authorization"));
        if (valid) {
            QCOMPARE(controller.backendCertificate().toDer(), TlsFixture::replacementCertificate().toDer());
            QVERIFY(controller.diagnosticText().contains(QStringLiteral("The server certificate changed and was verified with your access token.")));
        } else {
            QCOMPARE(controller.backendCertificate().toDer(), TlsFixture::certificate().toDer());
            QCOMPARE(controller.state()["errorKind"].toString(), QStringLiteral("certificate"));
            controller.refresh(); QTRY_VERIFY(!controller.state()["loading"].toBool());
            QCOMPARE(server.requests.size(), 1);
        }
        QCOMPARE(QUrl(controller.backendUrl()).scheme(), QStringLiteral("https"));
    }
    void successfulPinRotationNotifiesThatDirectoryWasCleared() {
        ProofServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        ConnectProxyFixture proxy(server.serverPort()); QVERIFY(proxy.listen(QHostAddress::LocalHost));
        const auto previousProxy = QNetworkProxy::applicationProxy();
        const auto restoreProxy = qScopeGuard([previousProxy] { QNetworkProxy::setApplicationProxy(previousProxy); });
        QNetworkProxy::setApplicationProxy(proxy.proxy());
        QTemporaryDir dir; SettingsService settings(dir.filePath("settings.json"), false);
        auto value = settings.value(); value.connectionMode = "remote"; value.url = server.url();
        value.token = QString::fromUtf8(server.token);
        QVERIFY(settings.save(value).isEmpty());
        Controller controller(settings.path(), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        controller.refresh();
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        // The directory must publish its own change, not depend on credentials notifying.
        auto credentials = controller.findChild<CredentialService *>();
        QVERIFY(credentials);
        const QSignalBlocker blockCredentials(credentials);
        QStringList capabilities;
        connect(&controller, &Controller::providerDirectoryChanged, &controller, [&] { capabilities.append(controller.providersCapability()); });
        TlsFixture::configure(server, true);
        server.holdUsage = true;
        controller.refresh();
        QTRY_VERIFY(server.heldUsage);
        QCOMPARE(controller.backendCertificate().toDer(), TlsFixture::replacementCertificate().toDer());
        QCOMPARE(controller.providersCapability(), QStringLiteral("unknown"));
        QVERIFY(capabilities.contains(QStringLiteral("unknown")));
        sendResponse(server.heldUsage, TestUsage::snapshot());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
    }
    void firstLineRules_data() {
        QTest::addColumn<QString>("kind"); QTest::addColumn<QString>("name"); QTest::addColumn<QString>("expected");
        const auto row = [](const char *label, const char *kind, const char *name, const char *expected) {
            QTest::newRow(label) << QString::fromUtf8(kind) << QString::fromUtf8(name) << QString::fromUtf8(expected);
        };
        row("cli", "cli", "cursor-agent", "Your cursor-agent login on the server expired.");
        row("app", "app", "Cursor", "Your Cursor app sign-in on the server expired.");
        row("browser", "browser", "Firefox", "Your Firefox sign-in to cursor.com on the server expired.");
        row("desktop", "desktop", "Firefox", "The Firefox sign-in shared by Headroom expired.");
        row("desktop-unknown", "desktop", "browser", "The browser sign-in shared by Headroom expired.");
        row("api", "api", "API", "The credential sent to the server expired.");
        row("codex-name", "cli", "Codex", "Your ChatGPT login on the server expired.");
    }
    void firstLineRules() {
        QFETCH(QString, kind); QFETCH(QString, name); QFETCH(QString, expected);
        const auto p = provider("expired", kind, name);
        auto copy = LoginCopy::compose(p, "remote", "available");
        QCOMPARE(copy["title"].toString(), QStringLiteral("Sign-in expired"));
        QCOMPARE(copy["lines"].toStringList().first(), expected);
        copy = LoginCopy::compose(p, "local", "available");
        QCOMPARE(copy["lines"].toStringList().first(), expected.replace("on the server", "on this computer"));
    }
    void browserCopyRules_data() {
        QTest::addColumn<QString>("mode"); QTest::addColumn<QString>("sharing"); QTest::addColumn<bool>("checked");
        QTest::addColumn<QString>("line"); QTest::addColumn<bool>("open");
        const auto row = [](const char *label, const char *mode, const char *sharing, bool checked, const char *line, bool open) {
            QTest::newRow(label) << QString::fromUtf8(mode) << QString::fromUtf8(sharing) << checked << QString::fromUtf8(line) << open;
        };
        row("local", "local", "available", false, "Or sign in to cursor.com in your browser.", true);
        row("remote", "remote", "available", false, "Or sign in to cursor.com in a browser on this computer. Headroom shares it with the server.", true);
        row("ssh", "ssh", "available", false, "Or sign in to cursor.com in a browser on this computer. Headroom shares it with the server.", true);
        row("local-unavailable", "local", "unavailable", false, "Or sign in to cursor.com in Firefox.", true);
        row("insecure", "remote", "insecure", false, "Browser sign-ins on this computer can't be shared over an unencrypted connection. Update the server to turn on HTTPS, or connect with SSH.", false);
        row("disabled", "remote", "disabled", false, "Sharing browser sign-ins is turned off in Settings.", false);
        row("unsupported-server-browser", "remote", "unsupported", true, "Or sign in to cursor.com in Firefox on the server.", false);
        row("unavailable-server-browser", "remote", "unavailable", true, "Or sign in to cursor.com in Firefox on the server.", false);
        row("unsupported-no-browser", "remote", "unsupported", false, "", false);
        row("unavailable-no-browser", "remote", "unavailable", false, "", false);
    }
    void browserCopyRules() {
        QFETCH(QString, mode); QFETCH(QString, sharing); QFETCH(bool, checked); QFETCH(QString, line); QFETCH(bool, open);
        auto p = provider("signed_out"); auto auth = p["auth"].toMap(); auth["source"] = QVariant();
        auth["sign_in_url"] = "https://cursor.com/login";
        auth["sign_in_command"] = "cursor-agent login";
        if (checked) auth["checked"] = QVariantList{QVariantMap{{"kind", "browser"}, {"name", "Firefox"}, {"status", "signed_out"}}};
        p["auth"] = auth;
        const auto copy = LoginCopy::compose(p, mode, sharing);
        QCOMPARE(copy["title"].toString(), QStringLiteral("Not signed in"));
        const auto lines = copy["lines"].toStringList();
        QCOMPARE(lines.first(), QStringLiteral("Headroom couldn't find a Cursor sign-in."));
        QCOMPARE(lines[1], mode == "local" ? QStringLiteral("Run cursor-agent login on this computer.") : QStringLiteral("Run cursor-agent login on the server."));
        QCOMPARE(lines.size(), line.isEmpty() ? 2 : 3);
        if (!line.isEmpty()) QCOMPARE(lines.last(), line);
        QCOMPARE(!copy["url"].toString().isEmpty(), open);
        QCOMPARE(copy["command"].toString(), QStringLiteral("cursor-agent login"));
    }
    void checkedNotes_data() {
        QTest::addColumn<QString>("entryKind");
        QTest::addColumn<QString>("status"); QTest::addColumn<QString>("expected");
        QTest::newRow("encrypted") << QStringLiteral("browser") << QStringLiteral("encrypted") << QStringLiteral("Chrome on the server is signed in, but Headroom can't read its cookies.");
        QTest::newRow("encrypted-app") << QStringLiteral("app") << QStringLiteral("encrypted") << QStringLiteral("Chrome on the server has an encrypted sign-in that Headroom can't read.");
        QTest::newRow("locked") << QStringLiteral("browser") << QStringLiteral("locked") << QStringLiteral("Close Chrome on the server so Headroom can read its sign-in, or use another browser.");
        QTest::newRow("expired") << QStringLiteral("browser") << QStringLiteral("expired") << QStringLiteral("Your Chrome on the server sign-in also expired.");
        QTest::newRow("unreadable") << QStringLiteral("browser") << QStringLiteral("unreadable") << QStringLiteral("Headroom couldn't read Chrome on the server.");
    }
    void checkedNotes() {
        QFETCH(QString, entryKind); QFETCH(QString, status); QFETCH(QString, expected);
        auto p = provider(); auto auth = p["auth"].toMap();
        auth["checked"] = QVariantList{QVariantMap{{"kind", "cli"}, {"name", "cursor-agent"}, {"status", "expired"}},
            QVariantMap{{"kind", "browser"}, {"name", "Firefox"}, {"status", "signed_in"}},
            QVariantMap{{"kind", "browser"}, {"name", "Edge"}, {"status", "signed_out"}},
            QVariantMap{{"kind", entryKind}, {"name", "Chrome"}, {"status", status}}}; p["auth"] = auth;
        const QVariantList helper{QVariantMap{{"name", "Brave"}, {"status", "unreadable"}}, QVariantMap{{"name", "Edge"}, {"status", "locked"}}};
        auto lines = LoginCopy::compose(p, "remote", "available", helper)["lines"].toStringList();
        QCOMPARE(lines.size(), 3); QCOMPARE(lines[1], expected); QCOMPARE(lines[2], QStringLiteral("Headroom couldn't read Brave."));
        lines = LoginCopy::compose(p, "local", "available", helper)["lines"].toStringList();
        QCOMPARE(lines[1], expected.replace(" on the server", ""));
    }
    void legacyAndSignedInErrors() {
        auto p = provider(); p.remove("auth"); QVERIFY(LoginCopy::compose(p, "local", "available").isEmpty());
        p = provider("signed_in"); p["needs_reauth"] = true;
        const auto copy = LoginCopy::compose(p, "remote", "available");
        QCOMPARE(copy["title"].toString(), QStringLiteral("Usage is unavailable"));
        QCOMPARE(copy["lines"].toStringList(), QStringList{QStringLiteral("Synthetic error")});
        auto auth = p["auth"].toMap(); auth["state"] = "signed_out"; auth["sign_in_url"] = "javascript:alert(1)";
        auth["sign_in_command"] = "login\nunsafe"; p["auth"] = auth;
        const auto invalid = LoginCopy::compose(p, "remote", "available");
        QVERIFY(invalid["url"].toString().isEmpty()); QVERIFY(invalid["command"].toString().isEmpty());
        p["provider_name"] = "Codex"; QCOMPARE(LoginCopy::compose(p, "local", "available")["lines"].toStringList().first(), QStringLiteral("Headroom couldn't find a ChatGPT sign-in."));
    }
};
QTEST_GUILESS_MAIN(LoginTest)
#include "test_login.moc"
