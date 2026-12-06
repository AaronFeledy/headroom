#include "usagefixture.h"
#include "trayvisual.h"
#include "usage.h"
#include <QFile>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QTemporaryDir>
#include <QtTest>
#include "statemachine_assertions.h"

class TraySelectionTest : public QObject {
    Q_OBJECT
    const QDateTime now = QDateTime::fromString("2026-09-08T12:00:00Z", Qt::ISODate);
    QVariantMap provider(QString name, QVariantList buckets, bool success = true) const {
        return {{"provider_name", name}, {"is_success", success}, {"buckets", buckets}};
    }
    QVariantMap ready() const { return {{"status", "ready"}, {"lastGood", now.toSecsSinceEpoch()}, {"updated", "Just updated"}}; }
    static QVariantMap tiered(const QString &id, int tier, double used, int remaining = 9000) {
        return {{"id", id}, {"label", id == "session" ? "5-Hour" : "Weekly"}, {"utilization", used}, {"tier", tier},
            {"resets_at", QDateTime::fromString("2026-09-08T12:00:00Z", Qt::ISODate).addSecs(remaining).toString(Qt::ISODate)}};
    }
    static QVariantMap byTier(const QString &, const QVariantMap &bucket) { return {{"severity", bucket["tier"]}}; }
    static QByteArray visibilitySnapshot(double claudeWeekly, double codexWeekly = 41, bool claudeAbsent = true) {
        auto rows = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        for (int i = 0; i < 2; ++i) {
            auto row = rows[i].toObject();
            auto buckets = row["buckets"].toArray();
            for (int b = 0; b < buckets.size(); ++b) {
                auto bucket = buckets[b].toObject();
                if (bucket["id"] == "weekly")
                    bucket["utilization"] = i == 0 ? claudeWeekly : codexWeekly;
                buckets[b] = bucket;
            }
            row["buckets"] = buckets;
            if (i == 0) row["account_presence"] = claudeAbsent ? "absent" : "present";
            rows[i] = row;
        }
        return QJsonDocument(rows).toJson();
    }
private slots:
    void init() {
        failOnStateMachineWarning();
    }
    void constrainedProviderRanksTierThenUsage() {
        const auto pick = [&](const QVariantList &rows, const QString &incumbent = {}) {
            return TrayVisual::constrainedProvider(rows, incumbent, byTier, now).key;
        };
        QCOMPARE(pick({provider("Claude", {tiered("weekly", 1, 90)}), provider("Codex", {tiered("weekly", 2, 40)})}), "Codex");
        QCOMPARE(pick({provider("Claude", {tiered("weekly", 2, 50)}), provider("Codex", {tiered("weekly", 2, 60)})}), "Codex");
        // The provider's most constrained meter counts, and equal readings keep the order.
        const auto claude = provider("Claude", {tiered("session", 0, 10), tiered("weekly", 3, 60)});
        QCOMPARE(pick({claude, provider("Codex", {tiered("weekly", 3, 60)})}), "Claude");
        QCOMPARE(TrayVisual::constrainedProvider({claude}, {}, byTier, now).meter, "weekly");
        auto work = provider("Claude (Work)", {tiered("weekly", 3, 70)});
        work["provider_type"] = "Claude"; work["account"] = QVariantMap{{"id", "work"}, {"label", "Work"}};
        QCOMPARE(pick({provider("Claude", {tiered("weekly", 1, 10)}), work}), "Claude:work");
    }
    void constrainedProviderHoldsCloseCompetitors() {
        const auto pick = [&](double challenger, int tier = 2, int heldTier = 2) {
            return TrayVisual::constrainedProvider({provider("Claude", {tiered("weekly", heldTier, 60)}),
                provider("Codex", {tiered("weekly", tier, challenger)})}, "Claude", byTier, now).key;
        };
        QCOMPARE(pick(64.9), "Claude");
        QCOMPARE(pick(65), "Codex");
        QCOMPARE(pick(10, 3), "Codex"); // A higher tier switches at once.
        QCOMPARE(pick(99, 2, 3), "Claude");
        // A held incumbent shows its own most constrained meter.
        const auto held = TrayVisual::constrainedProvider({provider("Claude", {tiered("weekly", 2, 60)}),
            provider("Codex", {tiered("session", 2, 64), tiered("weekly", 1, 90)})}, "Codex", byTier, now);
        QCOMPARE(held.key, "Codex");
        QCOMPARE(held.meter, "session");
    }
    void constrainedProviderRanksOnlyCurrentPercentReadings() {
        const auto pick = [&](const QVariantList &rows, const QString &incumbent) {
            return TrayVisual::constrainedProvider(rows, incumbent, byTier, now).key;
        };
        const auto codex = provider("Codex", {tiered("weekly", 0, 12)});
        // A failed incumbent yields even when it last read 100%.
        QCOMPARE(pick({provider("Claude", {tiered("weekly", 3, 100)}, false), codex}, "Claude"), "Codex");
        auto status = tiered("on_demand", 3, 100); status["measurement"] = "status";
        QCOMPARE(pick({provider("Cursor", {status}), codex}, "Cursor"), "Codex");
        // A passed window waits for its replacement instead of holding the tray.
        QCOMPARE(pick({provider("Claude", {tiered("session", 3, 100, -60)}), codex}, "Claude"), "Codex");
        QCOMPARE(pick({provider("Claude", {}, false), provider("Cursor", {status})}, "Claude"), QString());
    }
    void criticalStateCoversProvidersOffTheTray() {
        auto status = tiered("on_demand", 3, 100); status["measurement"] = "status";
        const auto model = TrayVisual::build(ready(), {provider("Claude", {tiered("weekly", 1, 40)}),
            provider("Codex", {tiered("session", 0, 10), tiered("weekly", 3, 99)}),
            provider("Grok", {tiered("weekly", 3, 99)}, false), provider("Cursor", {status})}, "Claude", {}, byTier, now);
        QCOMPARE(model.critical, (QHash<QString, bool>{{"Claude", false}, {"Codex", true}}));
        QCOMPARE(model.secondary, Usage::WarningLevel::Normal);
        QVERIFY(model.tooltip.startsWith("Claude · Weekly · 40% used"));
    }
    void ringShowsTheSelectedMeter() {
        const QVariantList rows{provider("Claude", {tiered("session", 0, 12), tiered("weekly", 3, 99)})};
        const auto model = TrayVisual::build(ready(), rows, "Claude", "weekly", byTier, now);
        QCOMPARE(model.used, 99);
        QCOMPARE(model.level, Usage::WarningLevel::Critical);
        QCOMPARE(model.secondary, Usage::WarningLevel::Normal);
        QVERIFY(model.tooltip.startsWith("Claude · Weekly · 99% used"));
        // A meter the provider no longer reports falls back to its first meter.
        const auto fallback = TrayVisual::build(ready(), rows, "Claude", "weekly_opus", byTier, now);
        QCOMPARE(fallback.used, 12);
        QCOMPARE(fallback.secondary, Usage::WarningLevel::Critical);
    }
    void firstVisibleProviderDrivesTheTray() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        ControllerFixture controller(dir.filePath("settings.json"), visibilitySnapshot(20));
        QTRY_COMPARE(controller.providers().size(), 4);
        QCOMPARE(controller.visibleProviders().size(), 3);
        QCOMPARE(controller.primary(), QStringLiteral("Codex"));
        QCOMPARE(controller.trayProvider(), QStringLiteral("Codex"));
    }

    void constrainedTrayChoosesAmongVisibleRowsOnly() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString path = dir.filePath("settings.json");
        QFile settings(path); QVERIFY(settings.open(QIODevice::WriteOnly));
        QVERIFY(settings.write(QByteArrayLiteral("{\"schemaVersion\":1,\"connectionMode\":\"local\",\"trayProvider\":\"constrained\"}")) > 0);
        settings.close();
        // The absent row would win every comparison if it were still a candidate.
        ControllerFixture controller(path, visibilitySnapshot(100, 90));
        QTRY_COMPARE(controller.visibleProviders().size(), 3);
        QCOMPARE(controller.primary(), QStringLiteral("Codex"));
        QCOMPARE(controller.trayProvider(), QStringLiteral("Codex"));
    }
    void trayReplacesPinnedCard_data() {
        QTest::addColumn<QString>("mode");
        QTest::newRow("first") << QString("first");
        QTest::newRow("constrained") << QString("constrained");
    }
    void trayReplacesPinnedCard() {
        QFETCH(QString, mode);
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto path = dir.filePath("settings.json");
        const auto snapshot = visibilitySnapshot(100, 90, false);
        ControllerFixture controller(path, snapshot);
        QVERIFY(controller.saveSettings({{"trayProvider", mode}}).isEmpty());
        QTRY_COMPARE(controller.trayProvider(), QString("Claude"));

        QVERIFY(controller.hideProvider("Claude"));
        QCOMPARE(controller.trayProvider(), QString("Codex"));
        controller.replaceSnapshot(snapshot);
        QCOMPARE(controller.trayProvider(), QString("Codex"));
        ControllerFixture restarted(path, snapshot);
        QVERIFY(restarted.trayProvider() != "Claude");
        QTRY_COMPARE(restarted.trayProvider(), QString("Codex"));
    }
};
QTEST_MAIN(TraySelectionTest)
#include "test_trayselection.moc"
