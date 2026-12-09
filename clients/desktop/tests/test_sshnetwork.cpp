#include "sshnetwork.h"

#include <QNetworkReply>
#include <QScopeGuard>
#include <QSignalSpy>
#include <QTest>
#include <optional>
#include "statemachine_assertions.h"

class SshNetworkTest final : public QObject {
    Q_OBJECT
private slots:
    void init() {
        failOnStateMachineWarning();
    }
    void validatesAddressesAndArguments()
    {
        QUrl address;
        QVERIFY(SshTransport::parseAddress(QStringLiteral("ssh://alice@example.test:2222"), &address));
        const auto args = SshTransport::arguments(address);
        QCOMPARE(args.last(), QStringLiteral("usage-server --ssh-stdio"));
        QCOMPARE(args.at(args.size() - 2), QStringLiteral("example.test"));
        QVERIFY(args.contains(QStringLiteral("BatchMode=yes")));
        QVERIFY(args.contains(QStringLiteral("StrictHostKeyChecking=yes")));
        QVERIFY(args.contains(QStringLiteral("ClearAllForwardings=yes")));
        QVERIFY(args.contains(QStringLiteral("ControlPath=none")));
        for (const QString &invalid : {QStringLiteral("ssh://-oProxyCommand=bad"), QStringLiteral("ssh://u:p@host"),
                 QStringLiteral("ssh://host/path"), QStringLiteral("ssh://host?"), QStringLiteral("ssh://host#"),
                 QStringLiteral("ssh://host name"), QStringLiteral("http://host")})
            QVERIFY2(!SshTransport::parseAddress(invalid), qPrintable(invalid));
    }

    void allowlistAcceptsOnlyTheResetAutomationRoutes()
    {
        // Pure decisions: no SSH process or fixture is involved.
        for (const QString &provider : {QStringLiteral("codex"), QStringLiteral("claude")}) {
            const QString path = "/api/v1/providers/" + provider + "/reset/automatic";
            QVERIFY(SshTransport::allowsRequest("PUT", path));
            QVERIFY(SshTransport::allowsBody("PUT", path));
            QVERIFY(SshTransport::allowsRequest("DELETE", path));
            QVERIFY(!SshTransport::allowsBody("DELETE", path));
            QVERIFY(SshTransport::allowsRequest("POST", "/api/v1/providers/" + provider + "/reset"));
            QVERIFY(SshTransport::allowsBody("POST", "/api/v1/providers/" + provider + "/reset"));
        }
        QVERIFY(SshTransport::allowsRequest("GET", "/api/v1/usage"));
        QVERIFY(!SshTransport::allowsBody("GET", "/api/v1/usage"));
        QVERIFY(SshTransport::allowsRequest("POST", "/api/v1/usage/refresh"));
        QVERIFY(!SshTransport::allowsBody("POST", "/api/v1/usage/refresh"));
        QVERIFY(SshTransport::allowsRequest("PUT", "/api/v1/providers/grok/credentials"));
        QVERIFY(SshTransport::allowsRequest("PUT", "/api/v1/providers/muse/credentials"));
        QVERIFY(SshTransport::allowsBody("PUT", "/api/v1/providers/muse/credentials"));
        QVERIFY(!SshTransport::allowsRequest("PUT", "/api/v1/providers/musecode/credentials"));
        QVERIFY(!SshTransport::allowsRequest("DELETE", "/api/v1/providers/codex/reset"));
        QVERIFY(!SshTransport::allowsRequest("DELETE", "/api/v1/usage"));
        QVERIFY(!SshTransport::allowsRequest("PUT", "/api/v1/providers/claude/reset/automatic/extra"));
        QVERIFY(!SshTransport::allowsRequest("PATCH", "/api/v1/providers/claude/reset/automatic"));
    }

    void providerControlsAllowOnlyFixedPaths()
    {
        QVERIFY(SshTransport::allowsRequest("GET", "/api/v1/providers"));
        QVERIFY(!SshTransport::allowsBody("GET", "/api/v1/providers"));
        QVERIFY(!SshTransport::allowsRequest("PUT", "/api/v1/providers"));
        QVERIFY(!SshTransport::allowsRequest("GET", "/api/v1/providers/"));
        for (const QString &id : {"claude", "codex", "cursor", "grok", "opencodego", "musecode", "antigravity", "muse"}) {
            const QString path = "/api/v1/providers/" + id + "/enabled";
            QVERIFY(SshTransport::allowsRequest("PUT", path));
            QVERIFY(SshTransport::allowsBody("PUT", path));
            QVERIFY(!SshTransport::allowsRequest("GET", path));
            QVERIFY(!SshTransport::allowsRequest("POST", path));
            QVERIFY(!SshTransport::allowsRequest("DELETE", path));
            QVERIFY(!SshTransport::allowsRequest("PUT", path + "/extra"));
        }
        QVERIFY(!SshTransport::allowsRequest("PUT", "/api/v1/providers/work/enabled"));
        QVERIFY(!SshTransport::allowsRequest("PUT", "/api/v1/providers/Cursor/enabled"));
    }

    void allowlistAcceptsOnlyAnEmptyLookPost()
    {
        const QString path = QStringLiteral("/api/v1/usage/look");
        QVERIFY(SshTransport::allowsRequest("POST", path));
        QVERIFY(!SshTransport::allowsBody("POST", path));
        QVERIFY(!SshTransport::allowsRequest("GET", path));
        QVERIFY(!SshTransport::allowsRequest("PUT", path));
        QVERIFY(!SshTransport::allowsRequest("POST", path + QStringLiteral("/extra")));
        QVERIFY(!SshTransport::allowsRequest("POST", path + QStringLiteral("?x=1")));
        QVERIFY(SshTransport::allowsRequest("POST", "/api/v1/usage/refresh"));
        QVERIFY(!SshTransport::allowsBody("POST", "/api/v1/usage/refresh"));
        QVERIFY(SshTransport::allowsRequest("PUT", "/api/v1/providers/muse/credentials"));
        QVERIFY(SshTransport::allowsBody("PUT", "/api/v1/providers/muse/credentials"));
    }

    void acceptsGoFieldOrderAfterEof()
    {
        SshNetworkAccessManager network(SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000});
        auto reply = network.get(QNetworkRequest(QUrl(QStringLiteral("ssh://valid/api/v1/usage"))));
        QSignalSpy finished(reply, &QNetworkReply::finished);
        QTRY_COMPARE(finished.size(), 1);
        QCOMPARE(reply->error(), QNetworkReply::NoError);
        QCOMPARE(reply->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt(), 200);
        QCOMPARE(reply->readAll(), QByteArrayLiteral("[]"));
        auto escaped = network.get(QNetworkRequest(QUrl(QStringLiteral("ssh://escaped/api/v1/usage"))));
        QSignalSpy escapedFinished(escaped, &QNetworkReply::finished);
        QTRY_COMPARE(escapedFinished.size(), 1);
        QCOMPARE(escaped->error(), QNetworkReply::NoError);
    }

    void rejectsMalformedAndFailedResponses_data()
    {
        QTest::addColumn<QString>("host");
        for (const QString &host : {QStringLiteral("duplicate"), QStringLiteral("badbase64"),
                 QStringLiteral("extra"), QStringLiteral("failure"), QStringLiteral("oversized")})
            QTest::newRow(qPrintable(host)) << host;
    }
    void rejectsMalformedAndFailedResponses()
    {
        QFETCH(QString, host);
        SshNetworkAccessManager network(SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000});
        auto reply = network.get(QNetworkRequest(QUrl(QStringLiteral("ssh://") + host + QStringLiteral("/api/v1/usage"))));
        QSignalSpy finished(reply, &QNetworkReply::finished);
        QTRY_COMPARE(finished.size(), 1);
        QVERIFY(reply->error() != QNetworkReply::NoError);
    }

    void timeoutCancellationAndMissingExecutable()
    {
        SshNetworkAccessManager timeoutNetwork(SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 30});
        auto timed = timeoutNetwork.get(QNetworkRequest(QUrl(QStringLiteral("ssh://delay/api/v1/usage"))));
        QSignalSpy timedFinished(timed, &QNetworkReply::finished);
        QTRY_COMPARE(timedFinished.size(), 1);
        QCOMPARE(timed->error(), QNetworkReply::TimeoutError);

        SshNetworkAccessManager cancelNetwork(SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000});
        auto cancelled = cancelNetwork.get(QNetworkRequest(QUrl(QStringLiteral("ssh://delay/api/v1/usage"))));
        QSignalSpy cancelledFinished(cancelled, &QNetworkReply::finished);
        cancelled->abort();
        QTRY_COMPARE(cancelledFinished.size(), 1);
        QCOMPARE(cancelled->error(), QNetworkReply::OperationCanceledError);

        SshNetworkAccessManager missing(SshOptions{QStringLiteral("/definitely/missing/headroom-ssh"), 1000});
        auto absent = missing.get(QNetworkRequest(QUrl(QStringLiteral("ssh://valid/api/v1/usage"))));
        QSignalSpy absentFinished(absent, &QNetworkReply::finished);
        QTRY_COMPARE(absentFinished.size(), 1);
        QCOMPARE(absent->error(), QNetworkReply::ConnectionRefusedError);
    }

    void rejectsDisallowedPathAndOversizedBody()
    {
        SshNetworkAccessManager network(SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000});
        auto disallowed = network.get(QNetworkRequest(QUrl(QStringLiteral("ssh://valid/api/v1/other"))));
        QSignalSpy disallowedFinished(disallowed, &QNetworkReply::finished); QTRY_COMPARE(disallowedFinished.size(), 1);
        QVERIFY(disallowed->error() != QNetworkReply::NoError);
        QNetworkRequest put(QUrl(QStringLiteral("ssh://valid/api/v1/providers/grok/credentials")));
        auto oversized = network.put(put, QByteArray(1024 * 1024 + 1, 'x'));
        QSignalSpy oversizedFinished(oversized, &QNetworkReply::finished); QTRY_COMPARE(oversizedFinished.size(), 1);
        QVERIFY(oversized->error() != QNetworkReply::NoError);
    }

    void allowsOnlyTheBodilessRefreshPost()
    {
        SshNetworkAccessManager network(SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000});
        const QNetworkRequest refresh(QUrl(QStringLiteral("ssh://valid/api/v1/usage/refresh")));
        auto accepted = network.post(refresh, QByteArray());
        QSignalSpy acceptedFinished(accepted, &QNetworkReply::finished); QTRY_COMPARE(acceptedFinished.size(), 1);
        QCOMPARE(accepted->error(), QNetworkReply::NoError);
        QCOMPARE(accepted->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt(), 202);
        QVERIFY(accepted->readAll().contains("\"accepted\""));
        // The receiver contract is an exact empty-body frame: payloads and other methods never leave the desktop.
        auto withBody = network.post(refresh, QByteArrayLiteral("{}"));
        QSignalSpy withBodyFinished(withBody, &QNetworkReply::finished); QTRY_COMPARE(withBodyFinished.size(), 1);
        QCOMPARE(withBody->error(), QNetworkReply::ContentOperationNotPermittedError);
        auto asGet = network.get(refresh);
        QSignalSpy asGetFinished(asGet, &QNetworkReply::finished); QTRY_COMPARE(asGetFinished.size(), 1);
        QCOMPARE(asGet->error(), QNetworkReply::ProtocolInvalidOperationError);
        auto asPut = network.put(refresh, QByteArray());
        QSignalSpy asPutFinished(asPut, &QNetworkReply::finished); QTRY_COMPARE(asPutFinished.size(), 1);
        QCOMPARE(asPut->error(), QNetworkReply::ProtocolInvalidOperationError);
        // A receiver that predates the endpoint answers 400 "invalid request"; that is a response, not a transport error.
        auto legacy = network.post(QNetworkRequest(QUrl(QStringLiteral("ssh://legacy/api/v1/usage/refresh"))), QByteArray());
        QSignalSpy legacyFinished(legacy, &QNetworkReply::finished); QTRY_COMPARE(legacyFinished.size(), 1);
        QCOMPARE(legacy->error(), QNetworkReply::NoError);
        QCOMPARE(legacy->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt(), 400);
        QCOMPARE(legacy->readAll(), QByteArrayLiteral("{\"error\":\"invalid request\"}"));
    }

    void sshChildProcessDropsHeadroomSecrets()
    {
        const QByteArrayList secrets{
            "USAGE_AUTH_TOKEN",
            "USAGE_CONFIG",
            "HEADROOM_AUTH_TOKEN",
            "HEADROOM_AUTH_TOKEN_FILE",
            "HEADROOM_CREDENTIAL_SNAPSHOT_ROOT",
            "HEADROOM_PUBLIC_LAUNCHER_PID",
            "HEADROOM_PUBLIC_LAUNCHER_PATH",
            "HEADROOM_PUBLIC_LAUNCHER_TOKEN",
        };
        QList<QPair<QByteArray, std::optional<QByteArray>>> saved;
        for (const auto &key : secrets) {
            if (qEnvironmentVariableIsSet(key.constData())) saved.append({key, qgetenv(key.constData())});
            else saved.append({key, std::nullopt});
            qputenv(key.constData(), "synthetic-secret");
        }
        auto restore = qScopeGuard([&] {
            for (const auto &[key, value] : saved) {
                if (value) qputenv(key.constData(), *value);
                else qunsetenv(key.constData());
            }
        });
        SshNetworkAccessManager network({QStringLiteral(SSH_FIXTURE_PATH), 2000});
        auto reply = network.get(QNetworkRequest(QUrl(QStringLiteral("ssh://envcheck/api/v1/usage"))));
        QSignalSpy finished(reply, &QNetworkReply::finished);
        QTRY_COMPARE(finished.size(), 1);
        QCOMPARE(reply->error(), QNetworkReply::NoError);
        QCOMPARE(reply->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt(), 200);
    }
};

QTEST_GUILESS_MAIN(SshNetworkTest)
#include "test_sshnetwork.moc"
