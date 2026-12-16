#include "credittracker.h"
#include "usagedetails.h"
#include <QFile>
#include <QJsonDocument>
#include <QJsonObject>
#include <QTemporaryDir>
#include <QtTest>

namespace {
QVariantMap codexProvider(double remaining, bool unlimited = false, bool success = true, const QString &state = QStringLiteral("ok")) {
    QVariantMap credits{
        {QStringLiteral("state"), state},
        {QStringLiteral("unit"), QStringLiteral("credits")},
        {QStringLiteral("label"), QStringLiteral("Credits")},
        {QStringLiteral("remaining"), remaining},
        {QStringLiteral("unlimited"), unlimited},
        {QStringLiteral("limit_reached"), false},
    };
    QVariantMap provider{
        {QStringLiteral("provider_name"), QStringLiteral("Codex")},
        {QStringLiteral("provider_type"), QStringLiteral("Codex")},
        {QStringLiteral("is_success"), success},
        {QStringLiteral("error"), success ? QVariant::fromValue(nullptr) : QVariant(QStringLiteral("Offline"))},
        {QStringLiteral("usage_details"), QVariantMap{{QStringLiteral("credits"), credits}}},
    };
    return provider;
}

QVariantMap usdProvider(const QString &name, qint64 cents, const QString &accountId = {}, bool success = true) {
    QVariantMap item{
        {QStringLiteral("currency"), QStringLiteral("USD")},
        {QStringLiteral("prepaid_remaining_minor"), cents},
        {QStringLiteral("auto_top_up_enabled"), true},
    };
    QVariantMap finances{
        {QStringLiteral("state"), QStringLiteral("ok")},
        {QStringLiteral("items"), QVariantList{item}},
    };
    QVariantMap provider{
        {QStringLiteral("provider_name"), accountId.isEmpty() ? name : name + QStringLiteral(" (Work)")},
        {QStringLiteral("provider_type"), name},
        {QStringLiteral("is_success"), success},
        {QStringLiteral("error"), success ? QVariant::fromValue(nullptr) : QVariant(QStringLiteral("Error"))},
        {QStringLiteral("usage_details"), QVariantMap{{QStringLiteral("finances"), finances}}},
    };
    if (!accountId.isEmpty()) provider[QStringLiteral("account")] = QVariantMap{{QStringLiteral("id"), accountId}};
    return provider;
}
}

class CreditTrackerTest : public QObject {
    Q_OBJECT
private slots:
    void firstObservationEstablishesBaselineWithoutDelta() {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        const QString path = dir.filePath(QStringLiteral("settings.credits.json"));
        CreditTracker tracker(path);

        QVERIFY(!tracker.observeProviders({codexProvider(56222.03), usdProvider(QStringLiteral("Grok"), 2002)}, QStringLiteral("local")));
        QVERIFY(tracker.pendingDelta(QStringLiteral("Codex")).isEmpty());
        QVERIFY(tracker.pendingDelta(QStringLiteral("Grok")).isEmpty());
        QVERIFY(tracker.claimDelta(QStringLiteral("Codex")).isEmpty());

        // Persisted file contains no raw provider names or URLs.
        QFile saved(path);
        QVERIFY(saved.open(QIODevice::ReadOnly));
        const QByteArray raw = saved.readAll();
        QVERIFY(!raw.contains("Codex"));
        QVERIFY(!raw.contains("Grok"));
        QVERIFY(!raw.contains("local"));
    }

    void hiddenChangesAccumulateAndPersistAcrossRestarts() {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        const QString path = dir.filePath(QStringLiteral("settings.credits.json"));

        {
            CreditTracker tracker(path);
            tracker.observeProviders({codexProvider(100.0), usdProvider(QStringLiteral("Claude"), 2500)}, QStringLiteral("local"));
            // Multiple polls arrive while UI is closed; baseline stays at last-viewed (100 / $25.00).
            QVERIFY(tracker.observeProviders({codexProvider(90.0), usdProvider(QStringLiteral("Claude"), 2400)}, QStringLiteral("local")));
            QCOMPARE(tracker.pendingDelta(QStringLiteral("Codex"))[QStringLiteral("text")].toString(), QString::fromUtf8("\u221210"));
            QVERIFY(tracker.observeProviders({codexProvider(75.5), usdProvider(QStringLiteral("Claude"), 2350)}, QStringLiteral("local")));
            QCOMPARE(tracker.pendingDelta(QStringLiteral("Codex"))[QStringLiteral("text")].toString(), QString::fromUtf8("\u221224.5"));
            QCOMPARE(tracker.pendingDelta(QStringLiteral("Claude"))[QStringLiteral("text")].toString(), QString::fromUtf8("\u2212$1.50"));
        }

        // App restarts before the user opened the UI: persisted baseline is still 100 / $25.00.
        {
            CreditTracker restarted(path);
            QVERIFY(restarted.observeProviders({codexProvider(75.5), usdProvider(QStringLiteral("Claude"), 3000)}, QStringLiteral("local")));
            const auto codexDelta = restarted.claimDelta(QStringLiteral("Codex"));
            QCOMPARE(codexDelta[QStringLiteral("text")].toString(), QString::fromUtf8("\u221224.5"));
            QCOMPARE(codexDelta[QStringLiteral("positive")].toBool(), false);
            const auto claudeDelta = restarted.claimDelta(QStringLiteral("Claude"));
            QCOMPARE(claudeDelta[QStringLiteral("text")].toString(), QStringLiteral("+$5.00"));
            QCOMPARE(claudeDelta[QStringLiteral("positive")].toBool(), true);
            // Claiming commits the new baseline: immediate re-claim or re-observe produces nothing.
            QVERIFY(restarted.claimDelta(QStringLiteral("Codex")).isEmpty());
            QVERIFY(!restarted.observeProviders({codexProvider(75.5), usdProvider(QStringLiteral("Claude"), 3000)}, QStringLiteral("local")));
        }

        // Another restart sees the committed baseline (75.5 / $30.00).
        {
            CreditTracker third(path);
            QVERIFY(!third.observeProviders({codexProvider(75.5), usdProvider(QStringLiteral("Claude"), 3000)}, QStringLiteral("local")));
            QVERIFY(third.pendingDelta(QStringLiteral("Codex")).isEmpty());
            QVERIFY(third.pendingDelta(QStringLiteral("Claude")).isEmpty());
        }
    }

    void dropToZeroProducesNegativeDeltaAndFailuresPreserveBaseline() {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        CreditTracker tracker(dir.filePath(QStringLiteral("settings.credits.json")));

        tracker.observeProviders({codexProvider(50.0), usdProvider(QStringLiteral("Cursor"), 1234)}, QStringLiteral("local"));
        // Transient error or stale reading never alters baseline or triggers a drop-to-zero.
        tracker.observeProviders({codexProvider(0.0, false, false), usdProvider(QStringLiteral("Cursor"), 0, {}, false)}, QStringLiteral("local"));
        QVERIFY(tracker.pendingDelta(QStringLiteral("Codex")).isEmpty());
        QVERIFY(tracker.pendingDelta(QStringLiteral("Cursor")).isEmpty());
        tracker.observeProviders({codexProvider(0.0, false, true, QStringLiteral("stale"))}, QStringLiteral("local"));
        QVERIFY(tracker.pendingDelta(QStringLiteral("Codex")).isEmpty());

        // Genuine fresh drop to zero produces the exact negative delta.
        QVERIFY(tracker.observeProviders({codexProvider(0.0), usdProvider(QStringLiteral("Cursor"), 0)}, QStringLiteral("local")));
        QCOMPARE(tracker.claimDelta(QStringLiteral("Codex"))[QStringLiteral("text")].toString(), QString::fromUtf8("\u221250"));
        QCOMPARE(tracker.claimDelta(QStringLiteral("Cursor"))[QStringLiteral("text")].toString(), QString::fromUtf8("\u2212$12.34"));
    }

    void separateAccountsAndConnectionsStayIsolated() {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        CreditTracker tracker(dir.filePath(QStringLiteral("settings.credits.json")));

        const auto work = usdProvider(QStringLiteral("Claude"), 1000, QStringLiteral("work"));
        const auto personal = usdProvider(QStringLiteral("Claude"), 5000);
        tracker.observeProviders({personal, work}, QStringLiteral("local"));
        QVERIFY(tracker.observeProviders({usdProvider(QStringLiteral("Claude"), 4500), work}, QStringLiteral("local")));
        QCOMPARE(tracker.claimDelta(QStringLiteral("Claude"))[QStringLiteral("text")].toString(), QString::fromUtf8("\u2212$5.00"));
        QVERIFY(tracker.pendingDelta(QStringLiteral("Claude (Work)")).isEmpty());

        // Switching connection establishes its own independent baseline without bogus delta.
        tracker.clearPending();
        QVERIFY(!tracker.observeProviders({usdProvider(QStringLiteral("Claude"), 9900)}, QStringLiteral("ssh:example")));
    }

    void newerSchemaStaysReadOnly() {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        const QString path = dir.filePath(QStringLiteral("settings.credits.json"));
        const QByteArray future = QByteArrayLiteral("{\"schemaVersion\":99,\"records\":[]}");
        {
            QFile file(path);
            QVERIFY(file.open(QIODevice::WriteOnly));
            QCOMPARE(file.write(future), future.size());
        }
        CreditTracker tracker(path);
        QVERIFY(tracker.isReadOnly());
        QVERIFY(!tracker.error().isEmpty());
        tracker.observeProviders({codexProvider(10.0)}, QStringLiteral("local"));
        tracker.observeProviders({codexProvider(20.0)}, QStringLiteral("local"));
        QCOMPARE(tracker.claimDelta(QStringLiteral("Codex"))[QStringLiteral("text")].toString(), QStringLiteral("+10"));
        QFile after(path);
        QVERIFY(after.open(QIODevice::ReadOnly));
        QCOMPARE(after.readAll(), future);
    }
};

QTEST_GUILESS_MAIN(CreditTrackerTest)
#include "test_credittracker.moc"
