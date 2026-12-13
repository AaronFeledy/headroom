#include "notifications.h"
#include "usage.h"
#include <QtTest>
#include "statemachine_assertions.h"
#include <limits>

class NotificationsTest : public QObject {
    Q_OBJECT
    static QDateTime time() {
        return QDateTime::fromString("2026-10-02T12:00:00Z", Qt::ISODate);
    }
    static QVariantMap bucket(double used, QDateTime reset, const QString &id = "weekly") {
        return {{"id", id}, {"label", id == "weekly" ? "Weekly" : "Session"}, {"utilization", used},
            {"resets_at", reset.isValid() ? QVariant(reset.toString(Qt::ISODateWithMs)) : QVariant()}};
    }
    static QVariantMap provider(const QVariantList &buckets, const QString &name = "Claude",
                                const QString &fingerprint = {}) {
        return {{"provider_name", name}, {"is_success", true}, {"needs_reauth", false}, {"buckets", buckets},
            {"rate_limit_reset_credits", QVariantMap{{"account_fingerprint", fingerprint}}}};
    }
private slots:
    void init() {
        failOnStateMachineWarning();
    }
    void legacyAndPendingEvents() {
        QVariantList rows;
        const QByteArray base = R"({"provider_name":"Claude","is_success":true,"needs_reauth":false,"error":null,"buckets":[]})";
        QVERIFY(Usage::parse("[" + base + "]", rows));
        QVERIFY(!rows.first().toMap().contains("usage_events"));
        auto row = QJsonDocument::fromJson(base).object();
        for (const auto &events : {QJsonValue(QJsonValue::Null), QJsonValue(QJsonArray{})}) {
            row["usage_events"] = events;
            QVERIFY(Usage::parse(QJsonDocument(QJsonArray{row}).toJson(), rows));
            const auto parsed = rows.first().toMap();
            QVERIFY(parsed.contains("usage_events"));
            QCOMPARE(parsed.value("usage_events").isNull(), events.isNull());
        }
    }
    void serverEventsAreAcknowledgedEvenWhileMuted() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        auto weekly = bucket(97, time().addDays(1));
        weekly["warning_level"] = 3;
        auto row = provider({weekly});
        row["usage_events"] = QVariantList{};
        notifications.observeServerEvents(row, true, true);
        auto event = QVariantMap{{"id", "1760000000000000000-00"}, {"kind", "quota_low"}, {"meter", "weekly"}, {"level", 3}};
        row["usage_events"] = QVariantList{event};
        notifications.observeServerEvents(row, true, true);
        notifications.observeServerEvents(row, true, true);
        QCOMPARE(native.size(), 1);
        QCOMPARE(native.first()[2].toInt(), 3);
        event["id"] = "1760000000000000001-00";
        row["usage_events"] = QVariantList{event};
        notifications.observeServerEvents(row, false, true);
        notifications.observeServerEvents(row, true, true);
        notifications.clearEventCursors();
        notifications.observeServerEvents(row, true, true);
        QCOMPARE(native.size(), 1);
    }
    void optionalReminderDoesNotMaskEarlyDrop() {
        const auto boundary = QDateTime::currentDateTimeUtc().addSecs(3600);
        for (bool unused : {false, true}) {
            Notifications notifications;
            QSignalSpy native(&notifications, &Notifications::desktopNotification);
            auto row = provider({bucket(0, boundary)});
            row["usage_events"] = QVariantList{};
            notifications.observeServerEvents(row, true, unused);
            row["usage_events"] = QVariantList{
                QVariantMap{{"id", "1760000000000000000-00"}, {"kind", "quota_reset"}, {"meter", "weekly"}, {"early", true}},
                QVariantMap{{"id", "1760000000000000000-01"}, {"kind", "unused_allowance"}, {"meter", "weekly"},
                    {"boundary", boundary.toSecsSinceEpoch()}}};
            notifications.observeServerEvents(row, true, unused);
            notifications.observeServerEvents(row, true, unused);
            QCOMPARE(native.size(), unused ? 2 : 1);
            QVERIFY(native.last()[0].toString().contains("reset early"));
            if (unused) QVERIFY(native.first()[0].toString().contains("Unused allowance"));
        }
    }
    void resumeOnlyPostsCurrentEvents() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        auto weekly = bucket(90, time().addDays(1));
        weekly["warning_level"] = 2;
        auto row = provider({weekly});
        row["usage_events"] = QVariantList{};
        notifications.observeServerEvents(row, true, true);
        auto event = [](int sequence, int level) {
            return QVariantMap{{"id", QString("1760000000000000000-0%1").arg(sequence)},
                {"kind", "quota_low"}, {"meter", "weekly"}, {"level", level}};
        };
        row["usage_events"] = QVariantList{event(0, 2), event(1, 3)};
        notifications.observeServerEvents(row, true, true);
        QCOMPARE(native.size(), 0);
        row["usage_events"] = QVariantList{event(2, 2), event(3, 2)};
        notifications.observeServerEvents(row, true, true);
        QCOMPARE(native.size(), 1);
    }
    void earlyUsageResetAcrossProvidersAndWindowChanges_data() {
        QTest::addColumn<QString>("name");
        QTest::addColumn<int>("newDeadline");
        for (const auto &name : {"Claude", "Codex", "Cursor", "Grok"}) {
            QTest::newRow(qPrintable(QString(name) + "-unchanged")) << QString(name) << 86400;
            QTest::newRow(qPrintable(QString(name) + "-restarted")) << QString(name) << 7 * 86400;
            QTest::newRow(qPrintable(QString(name) + "-idle")) << QString(name) << 0;
        }
    }
    void earlyUsageResetAcrossProvidersAndWindowChanges() {
        QFETCH(QString, name); QFETCH(int, newDeadline);
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto now = time();
        notifications.observeUsage({provider({bucket(42, now.addDays(1))}, name)}, true, now);
        auto cleared = bucket(0, newDeadline ? now.addSecs(newDeadline) : QDateTime());
        if (newDeadline == 7 * 86400) cleared["starts_at"] = now.toString(Qt::ISODate);
        const QVariantList snapshot {provider({cleared}, name)};
        notifications.observeUsage(snapshot, true, now.addSecs(60));
        QCOMPARE(native.size(), 1);
        QCOMPARE(notifications.unreadCount(), 1);
        QCOMPARE(native.first()[2].toInt(), 0); // Informational, not a warning.
        if (name == "Codex") QVERIFY(native.first()[0].toString().startsWith("ChatGPT"));
        notifications.present();
        const auto event = notifications.presented().first().toMap();
        QCOMPARE(event["target"].toString(), "meter_" + name + "_weekly");
        QVERIFY(event["message"].toString().contains("42.0% to 0%"));
        QVERIFY(notifications.claimHighlight(event["target"].toString()));
        QVERIFY(!notifications.claimHighlight(event["target"].toString()));
        notifications.endPresentation();
        notifications.observeUsage(snapshot, true, now.addSecs(120));
        QCOMPARE(native.size(), 1);
        QCOMPARE(notifications.unreadCount(), 0);
        notifications.present();
        QVERIFY(notifications.presented().isEmpty());
    }
    void scheduledUsageResetsStayQuiet_data() {
        QTest::addColumn<int>("remaining");
        QTest::addColumn<bool>("restarted");
        for (const int seconds : {-3600, -60, 0, 60, 899, 900, 901}) {
            QTest::newRow(qPrintable(QString::number(seconds) + "-same")) << seconds << false;
            QTest::newRow(qPrintable(QString::number(seconds) + "-new")) << seconds << true;
        }
    }
    void scheduledUsageResetsStayQuiet() {
        QFETCH(int, remaining); QFETCH(bool, restarted);
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto now = time(), oldDeadline = now.addSecs(remaining);
        notifications.observeUsage({provider({bucket(75, oldDeadline)})}, true, now.addSecs(-7200));
        notifications.observeUsage({provider({bucket(0, restarted ? now.addDays(7) : oldDeadline)})}, true, now);
        QCOMPARE(native.size(), remaining > 900 ? 1 : 0);
    }
    void onlyObservedZeroWithKnownOldDeadlineNotifies() {
        const auto now = time();
        for (const double used : {0.0, 0.01, 20.0, 41.9, 42.0, 43.0}) {
            Notifications notifications;
            QSignalSpy native(&notifications, &Notifications::desktopNotification);
            notifications.observeUsage({provider({bucket(42, now.addDays(1))})}, true, now);
            notifications.observeUsage({provider({bucket(used, now.addDays(7))})}, true, now.addSecs(60));
            QCOMPARE(native.size(), used == 0 ? 1 : 0);
        }
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        notifications.observeUsage({provider({bucket(42, {})})}, true, now);
        notifications.observeUsage({provider({bucket(0, now.addDays(7))})}, true, now.addSecs(60));
        notifications.observeUsage({provider({bucket(0, now.addDays(8))})}, true, now.addSecs(120));
        QCOMPARE(native.size(), 0); // Unknown prior schedule and zero-to-zero are not evidence.
    }
    void missingAndFailedReadingsNeverBecomeZero() {
        const auto now = time(), reset = now.addDays(1);
        const QVariantList high {provider({bucket(42, reset)})}, zero {provider({bucket(0, reset)})};
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        notifications.observeUsage(high, true, now);
        auto failed = provider({bucket(0, reset)}); failed["is_success"] = false;
        notifications.observeUsage({failed}, true, now.addSecs(60));
        QCOMPARE(native.size(), 0);
        notifications.observeUsage(zero, true, now.addSecs(120));
        QCOMPARE(native.size(), 1); // A transient error preserved the good baseline.
        notifications.resetUsageBaseline();
        for (const QVariantList missing : {QVariantList{}, QVariantList{provider({})}}) {
            notifications.observeUsage(high, true, now);
            notifications.observeUsage(missing, true, now.addSecs(60));
            notifications.observeUsage(zero, true, now.addSecs(120));
            QCOMPARE(native.size(), 1); // Removed provider/meter establishes a new baseline.
        }
        for (const QVariant invalid : {QVariant(), QVariant("bad"), QVariant(-1),
                                      QVariant(std::numeric_limits<double>::quiet_NaN())}) {
            notifications.observeUsage(high, true, now);
            auto unavailable = bucket(0, reset); unavailable["utilization"] = invalid;
            notifications.observeUsage({provider({unavailable})}, true, now.addSecs(60));
            QCOMPARE(native.size(), 1);
        }
    }
    void baselinesFollowAccountsSettingsAndNotificationPreference() {
        const auto now = time(), reset = now.addDays(1);
        auto snapshot = [&](double used, QString account = "a") {
            return QVariantList{provider({bucket(used, reset)}, "Codex", account)};
        };
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        notifications.observeUsage(snapshot(42), true, now);
        notifications.observeUsage(snapshot(0), false, now.addSecs(60));
        notifications.observeUsage(snapshot(0), true, now.addSecs(120));
        QCOMPARE(native.size(), 0);
        notifications.observeUsage(snapshot(42), true, now.addSecs(180));
        notifications.observeUsage(snapshot(0, "b"), true, now.addSecs(240));
        QCOMPARE(native.size(), 0);
        notifications.observeUsage(snapshot(42, "b"), true, now.addSecs(300));
        notifications.observeUsage(snapshot(0, "b"), true, now.addSecs(360));
        QCOMPARE(native.size(), 1);
        notifications.present();
        QVERIFY(!notifications.presented().first().toMap().contains("account_fingerprint"));
        notifications.observeUsage(snapshot(42, "c"), true, now.addSecs(420));
        QVERIFY(notifications.presented().isEmpty());
        QVERIFY(!notifications.claimHighlight("meter_Codex_weekly"));
        notifications.resetUsageBaseline();
        notifications.observeUsage(snapshot(0, "c"), true, now.addSecs(480));
        QCOMPARE(native.size(), 1);
        notifications.observeUsage(snapshot(42, "c"), true, now.addSecs(540));
        auto reauth = snapshot(0, "c").first().toMap();
        reauth["is_success"] = false; reauth["needs_reauth"] = true;
        notifications.observeUsage({reauth}, true, now.addSecs(600));
        notifications.observeUsage(snapshot(0, "c"), true, now.addSecs(660));
        QCOMPARE(native.size(), 1);
        notifications.observeUsage(snapshot(42, "c"), true, now.addSecs(720));
        auto planChange = snapshot(0, "c").first().toMap(); planChange["subtitle"] = "New plan";
        notifications.observeUsage({planChange}, true, now.addSecs(780));
        QCOMPARE(native.size(), 1);
    }
    void usageMetersAreIndependentAndConnectionCleanupPreservesOtherEvents() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto now = time(), reset = now.addDays(1);
        notifications.observeUsage({provider({bucket(42, reset), bucket(24, reset, "session")}),
            provider({bucket(64, reset)}, "Codex")}, true, now);
        notifications.observeUsage({provider({bucket(64, reset)}, "Codex"),
            provider({bucket(0, reset, "session"), bucket(0, reset)})}, true, now.addSecs(60));
        QCOMPARE(native.size(), 2);
        QCOMPARE(notifications.unreadCount(), 2);
        notifications.present();
        QVERIFY(notifications.claimHighlight("meter_Claude_session"));
        QVERIFY(notifications.claimHighlight("meter_Claude_weekly"));
        notifications.post("desktopUpdate", "Update", "Available");
        notifications.resetUsageBaseline();
        QCOMPARE(notifications.unreadCount(), 1);
        QVERIFY(notifications.presented().isEmpty());
        notifications.observeUsage({provider({bucket(0, reset)}, "Codex")}, true, now.addSecs(120));
        QCOMPARE(native.size(), 3); // Only the unrelated update added an alert.
    }
    void bankedResetChangesUseObservedCountsAndAccountBaselines_data() {
        QTest::addColumn<QString>("provider");
        QTest::addColumn<QString>("displayName");
        QTest::newRow("ChatGPT") << QString("Codex") << QString("ChatGPT");
        QTest::newRow("Claude") << QString("Claude") << QString("Claude");
    }
    void bankedResetChangesUseObservedCountsAndAccountBaselines() {
        QFETCH(QString, provider);
        QFETCH(QString, displayName);
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        notifications.observeBankedResetCount(provider, 3, "account-a", true);
        notifications.observeBankedResetCount(provider, 3, "account-a", true);
        notifications.observeBankedResetCount(provider, -1, "account-a", true);
        QCOMPARE(native.size(), 0);
        notifications.observeBankedResetCount(provider, 4, "account-a", true);
        QCOMPARE(native.size(), 1);
        QCOMPARE(notifications.unreadCount(), 1);
        notifications.present();
        auto event = notifications.presented().first().toMap();
        QCOMPARE(event["target"].toString(), "bankedResets_" + provider);
        QCOMPARE(event["title"].toString(), displayName + " banked resets increased");
        QCOMPARE(event["delta"].toLongLong(), 1);
        QVERIFY(event["message"].toString().contains("3 to 4"));
        QVERIFY(!event.values().contains("account-a"));
        notifications.endPresentation();
        notifications.observeBankedResetCount(provider, 1, "account-a", true);
        notifications.observeBankedResetCount(provider, 0, "account-a", true);
        QCOMPARE(native.size(), 3);
        QCOMPARE(notifications.unreadCount(), 1); // Latest change for this counter wins.
        notifications.present();
        event = notifications.presented().first().toMap();
        QCOMPARE(event["delta"].toLongLong(), -1);
        QCOMPARE(event["title"].toString(), displayName + " banked resets decreased");
        QCOMPARE(event["count"].toLongLong(), 0);
        notifications.observeBankedResetCount(provider, 8, "account-b", true);
        QCOMPARE(native.size(), 3);
        QVERIFY(notifications.presented().isEmpty()); // Old-account attention cannot leak.
        notifications.observeBankedResetCount(provider, 9, "account-b", false);
        notifications.observeBankedResetCount(provider, 9, "account-b", true);
        QCOMPARE(native.size(), 3);
        notifications.observeBankedResetCount(provider, 11, "account-b", true);
        notifications.present();
        QCOMPARE(notifications.presented().first().toMap()["delta"].toLongLong(), 2);
        notifications.resetBankedResetBaseline();
        notifications.observeBankedResetCount(provider, 1, "account-b", true);
        QCOMPARE(native.size(), 4);
        QCOMPARE(notifications.unreadCount(), 0);
        QVERIFY(notifications.presented().isEmpty());
    }
    void mutedEarlyResetAdvancesBaselineWithoutMutingPeersOrUpdates() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto now = time();
        const auto reset = now.addDays(1);
        const auto readings = [&](double used) {
            return QVariantList{provider({bucket(used, reset)}, "Claude"), provider({bucket(used, reset)}, "Codex")};
        };
        notifications.observeUsage(readings(42), true, now);
        notifications.observeUsage(readings(0), true, now.addSecs(60), {}, {"Claude"});
        QCOMPARE(native.size(), 1);
        QVERIFY(native.first()[0].toString().startsWith("ChatGPT"));

        notifications.observeUpdate("available", "99.0.0", {}, true);
        QCOMPARE(native.size(), 2);
        notifications.observeUsage(readings(0), true, now.addSecs(120));
        QCOMPARE(native.size(), 2);
        notifications.observeUsage(readings(10), true, now.addSecs(180));
        notifications.observeUsage(readings(0), true, now.addSecs(240));
        QCOMPARE(native.size(), 4);
        QVERIFY(native[2][0].toString().startsWith("Claude"));
    }
    void bankedResetBaselinesAreIndependent() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        notifications.observeBankedResetCount("Codex", 3, "same-fingerprint", true);
        notifications.observeBankedResetCount("Claude", 5, "same-fingerprint", true);
        QCOMPARE(native.size(), 0);
        notifications.observeBankedResetCount("Codex", 4, "same-fingerprint", true);
        notifications.observeBankedResetCount("Claude", 7, "same-fingerprint", true);
        QCOMPARE(native.size(), 2);
        QCOMPARE(notifications.unreadCount(), 2);
        notifications.observeBankedResetCount("Claude", 9, "new-account", true);
        QCOMPARE(native.size(), 2);
        QCOMPARE(notifications.unreadCount(), 1);
        notifications.present();
        QCOMPARE(notifications.presented().first().toMap()["target"].toString(), "bankedResets_Codex");
        notifications.observeBankedResetCount("Codex", 5, "same-fingerprint", true);
        QCOMPARE(native.size(), 3);
    }
    void automaticResetEventsUseEventBaselines() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto event = [](const QString &at, const QString &type, const QString &outcome = {},
                              const QString &reason = {}, const QString &kind = {}) {
            return QVariantMap{{"at", at}, {"event", type}, {"outcome", outcome},
                {"reason", reason}, {"kind", kind}};
        };
        // The first event on a connection establishes the baseline.
        notifications.observeAutomaticReset("Claude", event("t1", "requested", {}, {}, "weekly"), true);
        QCOMPARE(native.size(), 0);
        notifications.observeAutomaticReset("Claude", event("t1", "requested", {}, {}, "weekly"), true);
        // A used reset names the kind.
        notifications.observeAutomaticReset("Claude", event("t2", "completed", "reset", {}, "weekly"), true);
        QCOMPARE(native.size(), 1);
        QCOMPARE(notifications.unreadCount(), 1);
        notifications.observeAutomaticReset("Claude", event("t2", "completed", "reset", {}, "weekly"), true);
        QCOMPARE(native.size(), 1);
        notifications.present();
        auto posted = notifications.presented().first().toMap();
        QCOMPARE(posted["target"].toString(), QString("providerCard_Claude"));
        QVERIFY(posted["message"].toString().contains("was used"));
        QVERIFY(posted["message"].toString().contains("weekly"));
        notifications.endPresentation();
        // Other completed outcomes say it was requested and what the provider answered.
        notifications.observeAutomaticReset("Claude", event("t3", "completed", "already_redeemed"), true);
        QCOMPARE(native.size(), 2);
        QVERIFY(notifications.presented().isEmpty());
        notifications.present();
        QVERIFY(notifications.presented().first().toMap()["message"].toString().contains("already redeemed"));
        notifications.endPresentation();
        notifications.observeAutomaticReset("Claude", event("t4", "failed", {}, "outcome_unknown"), true);
        QCOMPARE(native.size(), 3);
        notifications.present();
        QVERIFY(notifications.presented().first().toMap()["message"].toString().contains("result is unknown"));
        notifications.endPresentation();
        notifications.observeAutomaticReset("Claude", event("t5", "failed", {}, "refused"), true);
        QCOMPARE(native.size(), 4);
        notifications.present();
        const auto refused = notifications.presented().first().toMap()["message"].toString();
        QVERIFY(refused.contains("could not be requested"));
        QVERIFY(refused.contains("No reset was used"));
        notifications.endPresentation();
        // Canceled reasons explain themselves, except a user or manual cancel.
        notifications.observeAutomaticReset("Claude", event("t6", "canceled", {}, "window_ended"), true);
        QCOMPARE(native.size(), 5);
        notifications.present();
        QVERIFY(notifications.presented().first().toMap()["message"].toString().contains("weekly window ended"));
        notifications.endPresentation();
        notifications.observeAutomaticReset("Claude", event("t7", "canceled", {}, "user"), true);
        notifications.observeAutomaticReset("Claude", event("t8", "canceled", {}, "manual_reset"), true);
        QCOMPARE(native.size(), 5);
        notifications.observeAutomaticReset("Claude", event("t9", "requested"), true);
        QCOMPARE(native.size(), 5);
    }
    void automaticResetBaselinesRespectSettingsAndConnections() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto event = [](const QString &at) {
            return QVariantMap{{"at", at}, {"event", "failed"}, {"reason", "outcome_unknown"}};
        };
        notifications.observeAutomaticReset("Codex", event("t1"), true);
        notifications.observeAutomaticReset("Codex", event("t2"), false);
        QCOMPARE(native.size(), 0);
        notifications.observeAutomaticReset("Codex", event("t2"), true);
        QCOMPARE(native.size(), 0);
        notifications.observeAutomaticReset("Codex", event("t3"), true);
        QCOMPARE(native.size(), 1);
        // A connection change reads the current event as the new baseline.
        notifications.resetAutomaticResetBaseline();
        notifications.observeAutomaticReset("Codex", event("t3"), true);
        QCOMPARE(native.size(), 1);
        notifications.observeAutomaticReset("Codex", event("t4"), true);
        QCOMPARE(native.size(), 2);
        // Providers keep independent baselines.
        notifications.observeAutomaticReset("Claude", event("t4"), true);
        QCOMPARE(native.size(), 2);
        notifications.observeAutomaticReset("Claude", event("t5"), true);
        QCOMPARE(native.size(), 3);
    }
    void automaticResetFirstEventAfterEmptyBaselineNotifies() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto event = [](const QString &at, const QString &type, const QString &outcome = {},
                              const QString &reason = {}, const QString &kind = {}) {
            return QVariantMap{{"at", at}, {"event", type}, {"outcome", outcome},
                {"reason", reason}, {"kind", kind}};
        };
        // Seeing the provider's automation state before any event is a baseline.
        notifications.observeAutomaticReset("Claude", {}, true);
        QCOMPARE(native.size(), 0);
        // The first real event after that baseline is news, exactly once.
        notifications.observeAutomaticReset("Claude", event("t2", "completed", "reset", {}, "weekly"), true);
        QCOMPARE(native.size(), 1);
        QVERIFY(notifications.presented().isEmpty());
        notifications.present();
        QCOMPARE(notifications.presented().first().toMap()["target"].toString(), QString("providerCard_Claude"));
        notifications.endPresentation();
        notifications.observeAutomaticReset("Claude", event("t2", "completed", "reset", {}, "weekly"), true);
        QCOMPARE(native.size(), 1);
        notifications.observeAutomaticReset("Claude", event("t3", "requested", {}, {}, "weekly"), true);
        QCOMPARE(native.size(), 1);
    }
    void automaticResetEventAlreadyPresentIsABaseline() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        const auto event = [](const QString &at, const QString &type, const QString &outcome = {},
                              const QString &reason = {}) {
            return QVariantMap{{"at", at}, {"event", type}, {"outcome", outcome},
                {"reason", reason}, {"kind", QString()}};
        };
        // A loud event that already exists on first observation is a baseline.
        notifications.observeAutomaticReset("Codex", event("t1", "completed", "reset"), true);
        QCOMPARE(native.size(), 0);
        // A connection change re-reads the current event as the new baseline.
        notifications.resetAutomaticResetBaseline();
        notifications.observeAutomaticReset("Codex", event("t1", "completed", "reset"), true);
        QCOMPARE(native.size(), 0);
        notifications.observeAutomaticReset("Codex", event("t2", "canceled", {}, "window_ended"), true);
        QCOMPARE(native.size(), 1);
        // Requested and user/manual cancellations remain silent.
        notifications.observeAutomaticReset("Codex", event("t3", "requested"), true);
        notifications.observeAutomaticReset("Codex", event("t4", "canceled", {}, "user"), true);
        notifications.observeAutomaticReset("Codex", event("t5", "canceled", {}, "manual_reset"), true);
        QCOMPARE(native.size(), 1);
    }
    void coalescesTargetsAndConsumesOnce() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        notifications.post("meter_Claude_session", "Warning", "First", 2);
        notifications.post("meter_Claude_session", "Critical", "Escalated", 3);
        notifications.post("meter_Codex_weekly", "Warning", "Different meter", 2);
        QCOMPARE(notifications.unreadCount(), 2);
        QCOMPARE(native.size(), 3);
        notifications.present();
        QCOMPARE(notifications.unreadCount(), 0);
        QCOMPARE(notifications.presented().size(), 2);
        QCOMPARE(notifications.presented().first().toMap()["message"].toString(), "Escalated");
        QVERIFY(notifications.claimHighlight("meter_Claude_session"));
        QVERIFY(!notifications.claimHighlight("meter_Claude_session"));
        notifications.present();
        QVERIFY(notifications.claimHighlight("meter_Codex_weekly"));
        notifications.endPresentation();
        notifications.present();
        QVERIFY(notifications.presented().isEmpty());
        QVERIFY(!notifications.claimHighlight("meter_Claude_session"));
        notifications.post("meter_Claude_session", "Warning", "New episode", 2);
        notifications.present();
        QVERIFY(notifications.claimHighlight("meter_Claude_session"));
    }
    void hiddenEventsSurvivePresentationEndAndStateIsBounded() {
        Notifications notifications;
        for (int i = 0; i < Notifications::MaxPending + 10; ++i)
            notifications.post(QString::number(i), "Warning", "Synthetic");
        QCOMPARE(notifications.unreadCount(), Notifications::MaxPending);
        notifications.endPresentation();
        QCOMPARE(notifications.unreadCount(), Notifications::MaxPending);
        notifications.present();
        QVERIFY(!notifications.claimHighlight("0"));
        QVERIFY(notifications.claimHighlight(QString::number(Notifications::MaxPending + 9)));
        notifications.post("new", "Warning", "Synthetic");
        notifications.present();
        QCOMPARE(notifications.presented().size(), Notifications::MaxPending);
        QVERIFY(!notifications.claimHighlight("10"));
    }
    void updateChecksDoNotRearmSeenVersions() {
        Notifications notifications;
        QSignalSpy native(&notifications, &Notifications::desktopNotification);
        notifications.observeUpdate("checking", "", "Checking", true);
        notifications.observeUpdate("available", "8.5.0", "Available", true);
        QCOMPARE(notifications.unreadCount(), 1);
        notifications.present(); notifications.endPresentation();
        notifications.observeUpdate("checking", "8.5.0", "Checking", true);
        notifications.observeUpdate("available", "8.5.0", "Available", true);
        QCOMPARE(notifications.unreadCount(), 0);
        notifications.observeUpdate("staged", "8.5.0", "Restart", true);
        QCOMPARE(notifications.unreadCount(), 1);
        notifications.observeUpdate("failed", "8.5.0", "Could not apply", true);
        QCOMPARE(notifications.unreadCount(), 1);
        QCOMPARE(native.size(), 3);
        notifications.present(); notifications.endPresentation();
        notifications.observeUpdate("available", "8.6.0", "Available", false);
        notifications.observeUpdate("available", "8.6.0", "Available", true);
        QCOMPARE(notifications.unreadCount(), 0);
        notifications.observeUpdate("available", "8.7.0", "Available", true);
        QCOMPARE(notifications.unreadCount(), 1);
    }
};
QTEST_MAIN(NotificationsTest)
#include "test_notifications.moc"
