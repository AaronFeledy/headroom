#include "usagefixture.h"
#include "usage.h"
#include "controller.h"
#include "appinfo.h"
#include "http_assertions.h"
#include "tls_fixture.h"
#include <QtTest>
#include "statemachine_assertions.h"
#include <QTcpServer>
#include <QTcpSocket>
#include <QProcess>
#include <QTemporaryDir>
#include <QFile>
#include <QFileInfo>
#include <QUuid>
#include <QJsonDocument>
#include <QJsonArray>
#include <QJsonObject>
#include <cmath>
using TestUsage::disabledCredentials;

class UsageTest : public QObject {
    Q_OBJECT
private slots:
    void init() {
        failOnStateMachineWarning();
    }
    void initTestCase() {
        failOnStateMachineWarning();
        QVERIFY2(TlsFixture::selectNativeTestBackend(), "SecureTransport is unavailable");
    }
    void cleanup() {
        qunsetenv("HEADROOM_FIXTURE_MODE");
        qunsetenv("HEADROOM_FIXTURE_RECORD");
        qunsetenv("HEADROOM_CREDENTIAL_FIXTURE_MODE");
        qunsetenv("HEADROOM_CREDENTIAL_FIXTURE_RECORD");
    }
    void providerDiagnosticsAreBoundedRedactedAndDeduplicated() {
        QTemporaryDir dir;
        class SnapshotController final : public Controller {
        public:
            using Controller::Controller;
            using Controller::acceptSnapshot;
            void refresh() override {}
        };
        SnapshotController controller(dir.filePath("settings.json"), nullptr, false, {}, disabledCredentials(), {}, false);
        auto provider = QJsonDocument::fromJson(TestUsage::snapshotWithFetchStatus(
            "2026-10-31T12:00:00.000Z", "secret-credential-epoch")).array()[0].toObject();
        provider["subtitle"] = "secret-account";
        provider["provider_name"] = "Claude (secret-account)";
        provider["provider_type"] = "Claude";
        provider["account"] = QJsonObject{{"id", "work"}, {"label", "secret-account"}};
        auto status = provider["fetch_status"].toObject();
        QJsonObject details{{"operation", "profile"}, {"http_status", 429},
            {"retry_after", "2026-10-31T12:10:00.000Z"}, {"next_attempt_at", "2026-10-31T12:10:00.000Z"},
            {"cooldown_until", "2026-10-31T12:10:00.000Z"}, {"cooldown_source", "retry_after"},
            {"raw_body", "secret-response"}, {"url", "https://secret-url"}};
        status["diagnostics"] = details; provider["fetch_status"] = status;
        QVariantList parsed;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
        const auto normalized = parsed[0].toMap()["fetch_status"].toMap()["diagnostics"].toMap();
        QVERIFY(!normalized.contains("raw_body")); QVERIFY(!normalized.contains("url"));
        auto codex = QJsonDocument::fromJson(TestUsage::snapshotWithFetchStatus(
            "2026-10-31T12:00:00.000Z", "codex-epoch")).array()[1].toObject();
        QCOMPARE(codex["provider_name"].toString(), QStringLiteral("Codex"));
        QVariantList withCodex;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider, codex}).toJson(), withCodex));
        controller.acceptSnapshot(withCodex); controller.acceptSnapshot(withCodex);
        auto text = controller.diagnosticText();
        QVERIFY(text.contains("ChatGPT: fetched"));
        QCOMPARE(text.count("request profile"), 1);
        QVERIFY(text.contains("HTTP 429")); QVERIFY(text.contains("usage ok"));
        QVERIFY(text.contains("Claude:work: fetched"));
        QVERIFY(text.contains("next_attempt_at 2026-10-31T12:10:00.000Z"));
        QVERIFY(text.contains("desktop PID")); QVERIFY(!text.contains("secret"));
        details["operation"] = "secret-operation"; details["http_status"] = 429.5;
        details["cooldown_source"] = "secret-source"; details["retry_after"] = "https://secret-url";
        status["fetched_at"] = "2026-10-31T12:01:00.000Z"; status["diagnostics"] = details;
        provider["fetch_status"] = status;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
        const auto cleaned = parsed[0].toMap()["fetch_status"].toMap()["diagnostics"].toMap();
        QVERIFY(!cleaned.contains("operation")); QVERIFY(!cleaned.contains("http_status"));
        QVERIFY(!cleaned.contains("cooldown_source")); QVERIFY(!cleaned.contains("retry_after"));
        controller.acceptSnapshot(parsed); QVERIFY(!controller.diagnosticText().contains("secret"));
        controller.clearDiagnostics(); QVERIFY(controller.diagnostics().isEmpty());
        QVERIFY(controller.diagnosticText().isEmpty());
        controller.acceptSnapshot(parsed); QVERIFY(!controller.diagnostics().isEmpty());
        // Optional malformed diagnostics never invalidate otherwise usable usage.
        details["next_attempt_at"] = "secret-invalid-time"; status["diagnostics"] = details; provider["fetch_status"] = status;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
        QVERIFY(!parsed[0].toMap()["fetch_status"].toMap().contains("diagnostics"));
    }
    void resetTimeLabelsUseLocalCalendarDays_data() {
        QTest::addColumn<QString>("nowStamp");
        QTest::addColumn<QString>("resetStamp");
        QTest::addColumn<QString>("day");
        QTest::addColumn<QTime>("time");
        const QString monday = "2026-09-21T12:00:00-05:00";
        QTest::newRow("today") << monday << "2026-09-21T18:30:00Z" << "Today" << QTime(13, 30);
        QTest::newRow("tomorrow") << monday << "2026-09-22T18:30:00Z" << "Tomorrow" << QTime(13, 30);
        QTest::newRow("tomorrow-in-minutes") << "2026-09-21T23:55:00-05:00" << "2026-09-22T05:05:00Z" << "Tomorrow" << QTime(0, 5);
        QTest::newRow("tomorrow-nearly-48-hours") << "2026-09-21T00:01:00-05:00" << "2026-09-23T04:59:00Z" << "Tomorrow" << QTime(23, 59);
        QTest::newRow("weekday") << monday << "2026-09-23T18:30:00Z" << "Wednesday" << QTime(13, 30);
        QTest::newRow("six-calendar-days") << monday << "2026-09-27T18:30:00Z" << "Sunday" << QTime(13, 30);
        QTest::newRow("next-monday-in-6d5h") << "2026-09-21T23:00:00-05:00" << "2026-09-28T09:00:00Z" << "Mon, Sep 28" << QTime(4, 0);
        QTest::newRow("exact-week") << monday << "2026-09-28T17:00:00Z" << "Mon, Sep 28" << QTime(12, 0);
        QTest::newRow("over-week") << monday << "2026-09-29T18:30:00Z" << "Tue, Sep 29" << QTime(13, 30);
        QTest::newRow("next-year") << monday << "2027-01-01T18:30:00Z" << "Fri, Jan 1, 2027" << QTime(13, 30);
        QTest::newRow("past-date") << monday << "2026-09-20T18:30:00Z" << "Sun, Sep 20" << QTime(13, 30);
        QTest::newRow("utc-tomorrow-local-today") << monday << "2026-09-22T02:00:00Z" << "Today" << QTime(21, 0);
    }
    void resetTimeLabelsUseLocalCalendarDays() {
        QFETCH(QString, nowStamp); QFETCH(QString, resetStamp); QFETCH(QString, day); QFETCH(QTime, time);
        const QLocale locale(QLocale::English, QLocale::UnitedStates);
        const auto now = QDateTime::fromString(nowStamp, Qt::ISODate);
        QCOMPARE(Usage::resetTimeLabel(resetStamp, now, locale), day + " at " + locale.toString(time, QLocale::ShortFormat));
    }
    void resetTimeLabelsHandleInvalidAndDaylightSaving() {
        const QLocale locale(QLocale::English, QLocale::UnitedStates);
        const QTimeZone zone("America/Chicago");
        QVERIFY(zone.isValid());
        const QDateTime now(QDate(2026, 10, 31), QTime(23, 30), zone);
        QCOMPARE(Usage::resetTimeLabel("2026-11-01T08:30:00Z", now, locale),
            "Tomorrow at " + locale.toString(QTime(2, 30), QLocale::ShortFormat));
        QVERIFY(Usage::resetTimeLabel({}, now, locale).isEmpty());
        QVERIFY(Usage::resetTimeLabel("not a date", now, locale).isEmpty());
        QVERIFY(Usage::resetTimeLabel("2026-11-01T08:30:00Z", {}, locale).isEmpty());
        const QLocale german(QLocale::German, QLocale::Germany);
        QCOMPARE(Usage::resetTimeLabel("2026-11-01T08:30:00Z", now, german), "Tomorrow at 02:30");
    }
    void parseContract() {
        QVariantList providers; QVERIFY(Usage::parse(TestUsage::snapshot(), providers)); QCOMPARE(providers.size(), 4);
        QCOMPARE(providers[0].toMap()["provider_name"].toString(), "Claude");
        QCOMPARE(providers[0].toMap()["buckets"].toList().size(), 3);
        QCOMPARE(providers[1].toMap()["provider_name"].toString(), QString("Codex"));
        QCOMPARE(providers[1].toMap()["display_name"].toString(), QString("ChatGPT"));
        const auto original = providers;
        for (const QByteArray bad : {QByteArray("{}"), QByteArray("[null]"), QByteArray("[{}]"), QByteArray("not json")}) {
            QVERIFY(!Usage::parse(bad, providers)); QCOMPARE(providers, original);
        }
    }
    void openCodeGoSnapshotParsesWithDisplayNameAndBuckets() {
        const QByteArray row = QByteArrayLiteral(R"({"provider_name":"OpenCodeGo","provider_type":"OpenCodeGo","account":null,
 "primary_label":"5-Hour","secondary_label":"Weekly","show_secondary":true,"subtitle":null,
 "current":{"utilization":42,"resets_at":"2026-11-13T12:00:00Z"},
 "weekly":{"utilization":61,"resets_at":"2026-11-16T00:00:00Z"},
 "buckets":[
  {"id":"session","label":"5-Hour","utilization":42,"resets_at":"2026-11-13T12:00:00Z","status_text":null,"starts_at":null,"detail_text":null,"measurement":"percent"},
  {"id":"weekly","label":"Weekly","utilization":61,"resets_at":"2026-11-16T00:00:00Z","status_text":null,"starts_at":null,"detail_text":null,"measurement":"percent"},
  {"id":"monthly","label":"Monthly","utilization":18,"resets_at":"2026-12-01T00:00:00Z","status_text":null,"starts_at":null,"detail_text":null,"measurement":"percent"}],
 "error":null,"needs_reauth":false,"is_success":true,"rate_limit_reset_credits":null,
 "auth":{"state":"signed_in","source":{"kind":"cli","name":"OpenCode"},"sign_in_command":null,"sign_in_url":null,"accepts_browser_credentials":false,"checked":[]},
 "usage_details":null,"reset_automation":null})");
        QVariantList providers;
        QVERIFY(Usage::parse("[" + row + "]", providers));
        QCOMPARE(providers.size(), 1);
        const auto parsed = providers.first().toMap();
        QCOMPARE(parsed["provider_name"].toString(), QString("OpenCodeGo"));
        QCOMPARE(parsed["provider_type"].toString(), QString("OpenCodeGo"));
        QCOMPARE(parsed["display_name"].toString(), QString("OpenCode Go"));
        QCOMPARE(Usage::displayName("OpenCodeGo"), QString("OpenCode Go"));
        QCOMPARE(Usage::displayName("opencodego"), QString("OpenCode Go"));
        QCOMPARE(Usage::displayName("Codex"), QString("ChatGPT"));
        const auto buckets = parsed["buckets"].toList();
        QCOMPARE(buckets.size(), 3);
        const QStringList ids{"session", "weekly", "monthly"};
        for (int i = 0; i < buckets.size(); ++i) {
            const auto bucket = buckets[i].toMap();
            QCOMPARE(bucket["id"].toString(), ids.at(i));
            QCOMPARE(bucket["measurement"].toString(), QString("percent"));
            QVERIFY(bucket["starts_at"].isNull());
            QVERIFY(Usage::isPercent(bucket));
        }
        QCOMPARE(buckets[0].toMap()["label"].toString(), QString("5-Hour"));
        QCOMPARE(buckets[2].toMap()["label"].toString(), QString("Monthly"));
        QCOMPARE(buckets[2].toMap()["utilization"].toDouble(), 18.0);
        QCOMPARE(parsed["auth"].toMap()["state"].toString(), QString("signed_in"));
        QCOMPARE(parsed["auth"].toMap()["source"].toMap()["kind"].toString(), QString("cli"));
        QCOMPARE(parsed["auth"].toMap()["accepts_browser_credentials"].toBool(), false);
        QVERIFY(parsed["rate_limit_reset_credits"].isNull());
    }
    void defaultOrderPlacesNewProvidersAfterGrok() {
        auto data = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        for (const auto name : {"MuseCode", "Muse", "OpenCodeGo", "Antigravity"})
            data.prepend(QJsonObject{{"provider_name", name}, {"is_success", true},
                {"error", QJsonValue::Null}, {"needs_reauth", false}, {"buckets", QJsonArray{}}});
        QVariantList providers;
        QVERIFY(Usage::parse(QJsonDocument(data).toJson(), providers));
        QStringList names, displayed;
        for (const auto &provider : providers) {
            names << provider.toMap()["provider_name"].toString();
            displayed << provider.toMap()["display_name"].toString();
        }
        QCOMPARE(names, (QStringList{"Claude", "Codex", "Cursor", "Grok", "OpenCodeGo", "MuseCode", "Antigravity", "Muse"}));
        QCOMPARE(displayed.mid(4), (QStringList{"OpenCode Go", "Muse Code", "Antigravity", "Muse"}));
        QCOMPARE(Usage::displayName("musecode"), QString("Muse Code"));
    }
    void cliProviderPeriods_data() {
        QTest::addColumn<QString>("provider");
        QTest::addColumn<QString>("id");
        QTest::addColumn<QString>("label");
        QTest::addColumn<qint64>("seconds");
        QTest::addColumn<QString>("window");
        QTest::newRow("musecode session") << "MuseCode" << "session" << "5-Hour" << 5LL * 3600 << "5-hour window";
        QTest::newRow("musecode weekly") << "MuseCode" << "weekly" << "Weekly" << 7LL * 86400 << "7-day window";
        QTest::newRow("antigravity gemini session") << "Antigravity" << "session" << "Gemini 5-Hour" << 5LL * 3600 << "5-hour window";
        QTest::newRow("antigravity claude gpt session") << "Antigravity" << "session_claude_gpt" << "Claude and GPT 5-Hour" << 5LL * 3600 << "5-hour window";
        QTest::newRow("antigravity other session") << "Antigravity" << "session_gemini_argon_wtu" << "Argon 5-Hour" << 5LL * 3600 << "5-hour window";
        QTest::newRow("antigravity gemini weekly") << "Antigravity" << "weekly" << "Gemini Weekly" << 7LL * 86400 << "7-day window";
        QTest::newRow("antigravity claude gpt weekly") << "Antigravity" << "weekly_claude_gpt" << "Claude and GPT Weekly" << 7LL * 86400 << "7-day window";
        QTest::newRow("muse weekly") << "Muse" << "weekly" << "Weekly" << 7LL * 86400 << "7-day window";
        QTest::newRow("muse status-only extra") << "Muse" << "extra" << "Additional tokens" << 0LL << "";
        QTest::newRow("musecode unknown suffix") << "MuseCode" << "session_other" << "Other" << 0LL << "";
    }
    void cliProviderPeriods() {
        QFETCH(QString, provider); QFETCH(QString, id); QFETCH(QString, label);
        QFETCH(qint64, seconds); QFETCH(QString, window);
        const auto reset = QDateTime::fromString("2026-12-01T00:00:00Z", Qt::ISODate);
        const QVariantMap bucket{{"id", id}, {"label", label}, {"utilization", 50},
            {"resets_at", reset.toString(Qt::ISODate)}, {"starts_at", QVariant()}};
        const auto period = Usage::period(provider, bucket);
        QCOMPARE(period["seconds"].toLongLong(), seconds);
        QCOMPARE(period["label"].toString(), window);
        if (seconds > 0)
            QCOMPARE(Usage::pacing(provider, bucket, reset.addSecs(-seconds / 2))["expected"].toDouble(), 50.0);
    }
    void openCodeGoPeriods() {
        const auto reset = QDateTime::fromString("2026-12-01T00:00:00Z", Qt::ISODate);
        QVariantMap session{{"id", "session"}, {"label", "5-Hour"}, {"utilization", 42},
            {"resets_at", reset.toString(Qt::ISODate)}};
        auto window = Usage::period("OpenCodeGo", session);
        QCOMPARE(window["seconds"].toLongLong(), 5LL * 3600);
        QCOMPARE(window["step"].toLongLong(), 3600LL);
        QCOMPARE(window["unit"].toString(), QString("Hour"));
        QCOMPARE(window["label"].toString(), QString("5-hour window"));
        QCOMPARE(Usage::notches("OpenCodeGo", session).size(), 4);

        QVariantMap weekly{{"id", "weekly"}, {"label", "Weekly"}, {"utilization", 61},
            {"resets_at", reset.toString(Qt::ISODate)}};
        window = Usage::period("OpenCodeGo", weekly);
        QCOMPARE(window["seconds"].toLongLong(), 7LL * 86400);
        QCOMPARE(window["step"].toLongLong(), 86400LL);
        QCOMPARE(window["unit"].toString(), QString("Day"));
        QCOMPARE(Usage::notches("OpenCodeGo", weekly).size(), 6);

        QVariantMap monthly{{"id", "monthly"}, {"label", "Monthly"}, {"utilization", 18},
            {"resets_at", reset.toString(Qt::ISODate)}};
        window = Usage::period("OpenCodeGo", monthly);
        const int days = reset.addMonths(-1).daysTo(reset);
        QCOMPARE(window["seconds"].toLongLong(), qint64(days) * 86400);
        QCOMPARE(window["step"].toLongLong(), 7LL * 86400);
        QCOMPARE(window["unit"].toString(), QString("Week"));
        QCOMPARE(window["label"].toString(), QString("calendar-month window"));
        QCOMPARE(Usage::notches("OpenCodeGo", monthly).size(), (days - 1) / 7);
        const auto start = reset.addMonths(-1);
        const auto halfway = start.addSecs(start.secsTo(reset) / 2);
        QCOMPARE(Usage::pacing("OpenCodeGo", monthly, halfway)["expected"].toDouble(), 50.0);
    }
    void sharedWarningHysteresisContract_data() {
        QTest::addColumn<double>("used");
        QTest::addColumn<bool>("hasPacing");
        QTest::addColumn<double>("pressure");
        QTest::addColumn<int>("previous");
        QTest::addColumn<int>("expected");
        QFile file(QStringLiteral(WARNING_CONTRACT_FIXTURE));
        QVERIFY(file.open(QIODevice::ReadOnly));
        QJsonParseError error;
        const auto document = QJsonDocument::fromJson(file.readAll(), &error);
        QCOMPARE(error.error, QJsonParseError::NoError);
        QVERIFY(document.isObject());
        const auto fixture = document.object();
        QCOMPARE(fixture["schema"].toInt(), 1);
        const auto cases = fixture["cases"].toArray();
        QVERIFY(!cases.isEmpty());
        for (const auto &value : cases) {
            const auto scenario = value.toObject();
            int previous = scenario["previous"].toInt(0);
            const auto steps = scenario["steps"].toArray();
            QVERIFY(!steps.isEmpty());
            int index = 0;
            for (const auto &entry : steps) {
                const auto step = entry.toObject();
                const auto pressure = step["pressure"];
                const int expected = step["expected"].toInt();
                QTest::newRow(qPrintable(QString("%1-step-%2").arg(scenario["name"].toString()).arg(++index)))
                    << step["used"].toDouble() << !pressure.isNull() << pressure.toDouble()
                    << previous << expected;
                previous = expected;
            }
        }
    }
    void sharedWarningHysteresisContract() {
        QFETCH(double, used); QFETCH(bool, hasPacing); QFETCH(double, pressure);
        QFETCH(int, previous); QFETCH(int, expected);
        QCOMPARE(int(Usage::warningLevel(used, hasPacing, pressure, Usage::WarningLevel(previous))), expected);
    }
    void sharedAccountIdentityContract_data() {
        QTest::addColumn<QJsonValue>("account");
        QTest::addColumn<QJsonValue>("providerType");
        QTest::addColumn<QJsonValue>("expectedAccount");
        QTest::addColumn<QString>("expectedType");
        QFile file(QStringLiteral(USAGE_CONTRACT_FIXTURE));
        QVERIFY(file.open(QIODevice::ReadOnly));
        QJsonParseError error;
        const auto document = QJsonDocument::fromJson(file.readAll(), &error);
        QCOMPARE(error.error, QJsonParseError::NoError);
        QVERIFY(document.isObject());
        const auto fixture = document.object();
        const auto ids = fixture["account_ids"].toObject();
        const auto labels = fixture["account_labels"].toObject();
        const auto types = fixture["provider_types"].toObject();
        int index = 0;
        const auto add = [&](const QJsonValue &account, const QJsonValue &expected) {
            QTest::newRow(qPrintable(QString("account-%1").arg(index++)))
                << account << QJsonValue("Claude") << expected << QString("Claude");
        };
        for (const auto &id : ids["valid"].toArray())
            for (const auto &value : labels["valid"].toArray()) {
                const auto label = value.toObject();
                add(QJsonObject{{"id", id}, {"label", label["raw"]}},
                    QJsonObject{{"id", id}, {"label", label["normalized"]}});
            }
        for (const auto &id : ids["invalid"].toArray())
            add(QJsonObject{{"id", id}, {"label", "Work"}}, QJsonValue::Null);
        for (const auto &label : labels["invalid"].toArray())
            add(QJsonObject{{"id", "work"}, {"label", label}}, QJsonValue::Null);
        for (const auto &value : fixture["account_values"].toObject()["null_results"].toArray())
            add(value, QJsonValue::Null);
        for (const auto &group : {"valid", "invalid", "invalid_values"})
            for (const auto &type : types[group].toArray())
                QTest::newRow(qPrintable(QString("type-%1").arg(index++)))
                    << QJsonValue(QJsonValue::Null) << QJsonValue(type) << QJsonValue(QJsonValue::Null)
                    << (QString(group) == "valid" ? type.toString() : QString("Claude (Work)"));
        const QString supplementary = QString::fromUcs4(U"\U0001f600").repeated(32);
        QTest::newRow("type-supplementary-boundary") << QJsonValue(QJsonValue::Null)
            << QJsonValue(supplementary) << QJsonValue(QJsonValue::Null) << supplementary;
        QTest::newRow("type-supplementary-overlong") << QJsonValue(QJsonValue::Null)
            << QJsonValue(supplementary + "x") << QJsonValue(QJsonValue::Null) << QString("Claude (Work)");
    }
    void sharedAccountIdentityContract() {
        QFETCH(QJsonValue, account); QFETCH(QJsonValue, providerType);
        QFETCH(QJsonValue, expectedAccount); QFETCH(QString, expectedType);
        auto row = QJsonDocument::fromJson(TestUsage::snapshot()).array()[0].toObject();
        row["provider_name"] = "Claude (Work)"; row["provider_type"] = providerType; row["account"] = account;
        QVariantList parsed;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{row}).toJson(), parsed));
        QCOMPARE(parsed.size(), 1);
        QCOMPARE(QJsonValue::fromVariant(parsed[0].toMap()["account"]), expectedAccount);
        QCOMPARE(Usage::providerType(parsed[0].toMap()), expectedType);
    }
    void accountOrderSurvivesLabelChanges_data() {
        QTest::addColumn<bool>("pin");
        QTest::newRow("drag") << false;
        QTest::newRow("pin") << true;
    }
    void accountOrderSurvivesLabelChanges() {
        QFETCH(bool, pin);
        QTemporaryDir dir;
        const auto path = dir.filePath("settings.json");
        SettingsService initial(path, false);
        QVERIFY(initial.saveOrder({"Claude", "Claude:absent", "Codex"}, "Claude").isEmpty());
        auto base = QJsonDocument::fromJson(TestUsage::snapshot()).array()[0].toObject();
        auto extra = base;
        extra["provider_name"] = "Claude (Work)"; extra["provider_type"] = "Claude";
        extra["account"] = QJsonObject{{"id", "work"}, {"label", "Work"}};
        ControllerFixture controller(path, QJsonDocument(QJsonArray{base, extra}).toJson());
        controller.refresh();
        if (pin) controller.setPrimary("Claude (Work)");
        else controller.moveProvider("Claude (Work)", "Claude", false);
        SettingsService moved(path, false);
        QCOMPARE(moved.value().order, (QStringList{"Claude:work", "Claude", "Claude:absent", "Codex", "Cursor", "Grok", "OpenCodeGo", "MuseCode", "Antigravity", "Muse"}));
        QCOMPARE(moved.value().primary, "Claude:work");
        QCOMPARE(controller.primary(), "Claude (Work)");
        QFile saved(path); QVERIFY(saved.open(QIODevice::ReadOnly));
        const auto persisted = QJsonDocument::fromJson(saved.readAll()).object();
        saved.close(); // Windows cannot atomically replace a file that is still open.
        QCOMPARE(persisted["order"].toArray().first().toString(), "Claude:work");
        QCOMPARE(persisted["primary"].toString(), "Claude:work");
        extra["provider_name"] = "Claude (Office)";
        extra["account"] = QJsonObject{{"id", "work"}, {"label", "Office"}};
        const auto renamed = QJsonDocument(QJsonArray{base, extra}).toJson();
        controller.replaceSnapshot(renamed);
        QCOMPARE(controller.providers().first().toMap()["provider_name"].toString(), "Claude (Office)");
        QCOMPARE(controller.primary(), "Claude (Office)");
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "local"}, {"interval", 60}, {"notifications", true}}).isEmpty());
        SettingsService afterPanelSave(path, false);
        QCOMPARE(afterPanelSave.value().primary, "Claude:work");
        QCOMPARE(afterPanelSave.value().order, moved.value().order);
        ControllerFixture reopened(path, renamed); reopened.refresh();
        QCOMPARE(reopened.primary(), "Claude (Office)");
        ControllerFixture beforeFirstSnapshot(path, renamed);
        QVERIFY(beforeFirstSnapshot.providers().isEmpty());
        QCOMPARE(beforeFirstSnapshot.primary(), "Claude");
    }
    void settingsPatchKeepsAbsentFieldsAndRejectsUnknownKeys() {
        QTemporaryDir dir;
        ControllerFixture controller(dir.filePath("settings.json"));
        QVERIFY(controller.saveSettings({{"mode", "local"}, {"interval", 120.0}, {"trayProvider", "constrained"},
            {"unusedReminders", true}, {"showRemaining", true}}).isEmpty());
        QVERIFY(controller.saveSettings({{"notifications", false}}).isEmpty());
        const auto settings = controller.settings();
        QCOMPARE(settings["mode"].toString(), "local"); QCOMPARE(settings["interval"].toInt(), 120);
        QCOMPARE(settings["trayProvider"].toString(), "constrained"); QVERIFY(settings["unusedReminders"].toBool());
        QVERIFY(settings["showRemaining"].toBool());
        QVERIFY(!settings["notifications"].toBool());
        for (const auto &invalid : {QVariantMap{{"primary", "Codex"}}, QVariantMap{{"pinnedHiddenProviders", QStringList{"Claude"}}},
                QVariantMap{{"interval", "60"}},
                QVariantMap{{"interval", 60.5}}, QVariantMap{{"notifications", 1}}, QVariantMap{{"mode", "ftp"}},
                QVariantMap{{"trayProvider", "busiest"}}, QVariantMap{{"showRemaining", 1}}})
            QVERIFY(!controller.saveSettings(invalid).isEmpty());
        QCOMPARE(controller.settings(), settings);
        SettingsService saved(controller.settingsPath(), false);
        QCOMPARE(saved.value().trayProvider, QStringLiteral("constrained")); QVERIFY(saved.value().unusedReminders);
        QVERIFY(saved.value().showRemaining);
    }
    void accountIdentityNormalizationAndPrivateBridge() {
        auto rows = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        auto extra = rows[0].toObject();
        const QString label = "Work";
        const QString name = "Claude (" + label + ")";
        extra["provider_name"] = name;
        extra["provider_type"] = "Claude";
        extra["account"] = QJsonObject{{"id", "work"}, {"label", label}};
        extra["future_field"] = 1;
        rows.append(extra);
        QVariantList parsed;
        QVERIFY(Usage::parse(QJsonDocument(rows).toJson(), parsed));
        QCOMPARE(parsed[1].toMap()["provider_name"].toString(), name);
        QCOMPARE(parsed[2].toMap()["provider_name"].toString(), "Codex");
        QCOMPARE(Usage::providerType(parsed[0].toMap()), "Claude");
        QVERIFY(parsed[0].toMap()["account"].isNull());
        QTemporaryDir dir;
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(rows).toJson());
        controller.refresh();
        QCOMPARE(controller.providers()[1].toMap()["provider_name"].toString(), name);
        const auto session = controller.providers()[1].toMap()["buckets"].toList()[0].toMap();
        QVERIFY(controller.pacing(name, session)["available"].toBool());
        QVERIFY(controller.pacing(name, session)["detail"].toString().contains("5-hour window"));
        QCOMPARE(controller.notches(name, session).size(), 4);
        QVERIFY(controller.concern(name, session)["available"].toBool());
        const auto bridge = QJsonArray::fromVariantList(controller.providers());
        QJsonObject bridged;
        for (const auto &row : bridge)
            if (row.toObject()["provider_name"] == name) bridged = row.toObject();
        QCOMPARE(bridged["provider_type"].toString(), "Claude");
        QCOMPARE(bridged["account"].toObject()["id"].toString(), "work");
        QCOMPARE(bridged["account"].toObject()["label"].toString(), label);
        QCOMPARE(bridged["future_field"].toInt(), 1);
    }
    void explicitBucketsNeverInventMissingWindows() {
        QJsonObject provider{{"provider_name", "Codex"}, {"is_success", true},
            {"error", QJsonValue::Null}, {"needs_reauth", false},
            {"primary_label", "5-Hour"}, {"show_secondary", false},
            {"current", QJsonObject{{"utilization", 0}, {"resets_at", QJsonValue::Null}}},
            {"buckets", QJsonArray{}}};
        QVariantList parsed;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
        QVERIFY(parsed.first().toMap()["buckets"].toList().isEmpty());
        provider["buckets"] = QJsonArray{QJsonObject{{"id", "weekly"}, {"label", "Weekly"},
            {"utilization", 0}, {"resets_at", QJsonValue::Null}}};
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
        const auto buckets = parsed.first().toMap()["buckets"].toList();
        QCOMPARE(buckets.size(), 1);
        QCOMPARE(buckets.first().toMap()["id"].toString(), QString("weekly"));
        QCOMPARE(buckets.first().toMap()["utilization"].toDouble(), 0.0);
    }
    void pinnedWarningsAndBankedCountsStaySilentButAutomaticOutcomesPost() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto deadline = QDateTime::currentDateTimeUtc().addDays(4).toString(Qt::ISODate);
        const auto snapshot = [&](int used, int count, bool complete) {
            QJsonArray rows;
            for (const QString name : {"Claude", "Codex"}) {
                QJsonObject row{{"provider_name", name}, {"is_success", true}, {"error", QJsonValue::Null},
                    {"needs_reauth", false}, {"auth", QJsonObject{{"state", "signed_in"}}},
                    {"buckets", QJsonArray{QJsonObject{{"id", "weekly"}, {"label", "Weekly"},
                        {"utilization", used}, {"resets_at", deadline}}}}};
                if (name == "Claude") {
                    row["rate_limit_reset_credits"] = QJsonObject{{"available_count", count}, {"account_fingerprint", QString(64, 'a')}};
                    row["reset_automation"] = QJsonObject{{"armed", false}, {"last_event", complete
                        ? QJsonValue(QJsonObject{{"at", QDateTime::currentDateTimeUtc().toString(Qt::ISODateWithMs)},
                            {"event", "completed"}, {"outcome", "reset"}, {"kind", "weekly"}})
                        : QJsonValue(QJsonValue::Null)}};
                }
                rows.append(row);
            }
            return QJsonDocument(rows).toJson();
        };
        ControllerFixture controller(dir.filePath("settings.json"), snapshot(10, 3, false));
        QTRY_COMPARE(controller.providers().size(), 2);
        QVERIFY(controller.hideProvider("Claude"));
        QSignalSpy notices(controller.notifications(), &Notifications::desktopNotification);

        const auto critical = snapshot(100, 2, true);
        controller.replaceSnapshot(critical);
        QCOMPARE(notices.size(), 2);
        QCOMPARE(notices[0][2].toInt(), 0);
        QVERIFY(notices[0][1].toString().contains("was used"));
        QVERIFY(notices[1][0].toString().startsWith("ChatGPT"));
        QCOMPARE(notices[1][2].toInt(), 3);
        QCOMPARE(controller.concern("Claude", QVariantMap{{"id", "weekly"}})["severity"].toInt(), 3);

        QVERIFY(controller.showProvider("Claude"));
        controller.replaceSnapshot(critical);
        QCOMPARE(notices.size(), 2);
        controller.replaceSnapshot(snapshot(100, 4, false));
        QCOMPARE(notices.size(), 3);
        QVERIFY(notices.last()[1].toString().contains("2 to 4"));
    }
    void bankedResetNotificationsObserveSnapshotsOnly_data() {
        QTest::addColumn<QString>("provider");
        QTest::newRow("ChatGPT") << QString("Codex");
        QTest::newRow("Claude") << QString("Claude");
        QTest::newRow("Claude account") << QString("Claude (Work)");
    }
    void bankedResetNotificationsObserveSnapshotsOnly() {
        QFETCH(QString, provider);
        QTemporaryDir dir;
        const auto reset = QDateTime::currentDateTimeUtc().addDays(4).toString(Qt::ISODate);
        auto payload = [&](int count, const QString &fingerprint = QString(64, 'a'),
                           bool failed = false, bool missing = false) {
            const bool claude = provider.startsWith("Claude");
            auto providers = QJsonDocument::fromJson(claude ? TestUsage::snapshot()
                : TestUsage::snapshotWithCodex(0, 41, count, reset)).array();
            const int index = claude ? 0 : 1;
            auto reading = providers[index].toObject();
            if (provider == "Claude (Work)") {
                reading["provider_name"] = provider;
                reading["provider_type"] = "Claude";
                reading["account"] = QJsonObject{{"id", "work"}, {"label", "Work"}};
            }
            if (missing) reading.remove("rate_limit_reset_credits");
            else reading["rate_limit_reset_credits"] = QJsonObject{{"available_count", count}, {"account_fingerprint", fingerprint}};
            if (failed) { reading["is_success"] = false; reading["error"] = "Unavailable"; }
            providers[index] = reading;
            return QJsonDocument(providers).toJson();
        };
        ControllerFixture controller(dir.filePath("settings.json"), payload(3));
        QSignalSpy alerts(controller.notifications(), &Notifications::desktopNotification);
        QTRY_COMPARE(controller.providers().size(), 4);
        QCOMPARE(alerts.size(), 0);
        controller.replaceSnapshot(payload(4)); QCOMPARE(alerts.size(), 1);
        controller.replaceSnapshot(payload(4)); QCOMPARE(alerts.size(), 1);
        controller.replaceSnapshot(payload(0, QString(64, 'a'), true));
        controller.replaceSnapshot(payload(0, QString(64, 'a'), false, true));
        controller.replaceSnapshot(payload(-1)); // Invalid metadata is normalized to unknown.
        QCOMPARE(alerts.size(), 1);
        controller.replaceSnapshot(payload(2)); QCOMPARE(alerts.size(), 2);
        controller.notifications()->present();
        QCOMPARE(controller.notifications()->presented().last().toMap()["delta"].toLongLong(), -2);
        QCOMPARE(controller.notifications()->presented().last().toMap()["target"].toString(), "bankedResets_" + provider);
        controller.replaceSnapshot(payload(9, QString(64, 'b')));
        QCOMPARE(alerts.size(), 2);
        QCOMPARE(controller.notifications()->unreadCount(), 0);
        QVERIFY(controller.notifications()->presented().isEmpty());
        controller.replaceSnapshot(payload(0, QString(64, 'b')));
        QCOMPARE(alerts.size(), 3);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", "https://different.example.test"}, {"interval", 60}, {"notifications", true}}).isEmpty()); // Fixture refresh is synthetic; no network request.
        QCOMPARE(alerts.size(), 3);
        QCOMPARE(controller.notifications()->unreadCount(), 0);
    }
    void remindersSurviveBaselinesAndSupersedeMeterAlerts() {
        QTemporaryDir dir;
        const auto now = QDateTime::currentDateTimeUtc();
        const auto session = now.addSecs(2 * 3600).toString(Qt::ISODateWithMs);
        const auto weekly = now.addDays(3).toString(Qt::ISODateWithMs);
        const auto expires = now.addSecs(6 * 3600).toString(Qt::ISODateWithMs);
        const auto payload = [&](double used, const QString &sessionReset) {
            const QJsonArray kinds{TestUsage::claudeResetKind("weekly", "weekly reset", 2, true, QJsonArray{"weekly"}, false, expires)};
            return QJsonDocument(QJsonArray{QJsonObject{{"provider_name", "Claude"}, {"error", QJsonValue::Null},
                {"is_success", true}, {"needs_reauth", false},
                {"buckets", QJsonArray{
                    QJsonObject{{"id", "session"}, {"label", "5-Hour"}, {"utilization", used}, {"resets_at", sessionReset}},
                    QJsonObject{{"id", "weekly"}, {"label", "Weekly"}, {"utilization", 20}, {"resets_at", weekly}}}},
                {"rate_limit_reset_credits", QJsonObject{{"available_count", 2}, {"account_fingerprint", QString(64, 'b')},
                    {"usable_now", true}, {"kinds", kinds}}}}}).toJson();
        };
        ControllerFixture controller(dir.filePath("settings.json"), payload(40, session));
        QSignalSpy alerts(controller.notifications(), &Notifications::desktopNotification);
        QTRY_COMPARE(controller.providers().size(), 1);
        // The first fingerprinted reading resets the banked-count baseline, which
        // clears that counter's events; the expiry reminder posted after it stays.
        QCOMPARE(alerts.size(), 1);
        QVERIFY(alerts.last()[0].toString().endsWith("Banked reset expiring"));
        QCOMPARE(controller.notifications()->unreadCount(), 1);
        controller.notifications()->present();
        QCOMPARE(controller.notifications()->presented().first().toMap()["target"].toString(), "bankedResets_Claude");
        controller.notifications()->endPresentation();
        // Reaching the limit enters Critical too; one notification says the session is used up.
        controller.replaceSnapshot(payload(100, session));
        QCOMPARE(controller.concern("Claude", QVariantMap{{"id", "session"}})["severity"].toInt(), 3);
        QCOMPARE(alerts.size(), 2);
        QVERIFY(alerts.last()[0].toString().endsWith("Limit reached"));
        QCOMPARE(alerts.last()[2].toInt(), 3);
        // An early reset of a depleted session is reported once, as available again.
        controller.replaceSnapshot(payload(0, now.addSecs(5 * 3600).toString(Qt::ISODateWithMs)));
        QCOMPARE(alerts.size(), 3);
        QVERIFY(alerts.last()[0].toString().endsWith("Available again"));
        QVERIFY(QFileInfo::exists(dir.filePath("settings.reminders.json")));
        // A restarted desktop does not repeat what was already shown.
        ControllerFixture restarted(dir.filePath("settings.json"), payload(40, session));
        QSignalSpy restartedAlerts(restarted.notifications(), &Notifications::desktopNotification);
        QTRY_COMPARE(restarted.providers().size(), 1);
        QCOMPARE(restartedAlerts.size(), 0);
    }
    void pinnedSnapshotMutesEarlyResetsAndRecordsDueReminders() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto path = dir.filePath("settings.json");
        const auto now = QDateTime::currentDateTimeUtc();
        const auto snapshot = [](double used, const QDateTime &deadline) {
            QJsonArray rows;
            for (const QString name : {"Claude (Work)", "Codex"}) {
                QJsonObject row{{"provider_name", name}, {"is_success", true},
                    {"error", QJsonValue::Null}, {"needs_reauth", false},
                    {"auth", QJsonObject{{"state", "signed_in"}}},
                    {"buckets", QJsonArray{QJsonObject{{"id", "weekly"}, {"label", "Weekly"},
                        {"utilization", used}, {"resets_at", deadline.toString(Qt::ISODateWithMs)}}}}};
                if (name == "Claude (Work)") {
                    row["provider_type"] = "Claude";
                    row["account"] = QJsonObject{{"id", "work"}, {"label", "Work"}};
                }
                rows.append(row);
            }
            return QJsonDocument(rows).toJson();
        };
        const auto originalWindow = now.addDays(2);
        const auto due = snapshot(20, now.addSecs(12 * 3600));
        {
            ControllerFixture controller(path, snapshot(30, originalWindow));
            QVERIFY(controller.saveSettings({{"unusedReminders", true}}).isEmpty());
            QTRY_COMPARE(controller.providers().size(), 2);
            QVERIFY(controller.hideProvider("Claude (Work)"));
            QCOMPARE(SettingsService(path, false).value().pinnedHiddenProviders, QStringList{"Claude:work"});
            QSignalSpy notices(controller.notifications(), &Notifications::desktopNotification);

            controller.replaceSnapshot(snapshot(0, originalWindow));
            QCOMPARE(notices.size(), 1);
            QCOMPARE(notices.first()[0].toString(), QString("ChatGPT · Weekly · Usage reset early"));
            notices.clear();
            controller.replaceSnapshot(due);
            QCOMPARE(notices.size(), 1);
            QCOMPARE(notices.first()[0].toString(), QString("ChatGPT · Weekly · Unused allowance"));
            QVERIFY(controller.showProvider("Claude:work"));
        }
        // A visible Claude card would post on its first sample unless the
        // previous, muted evaluation persisted that reminder in its ledger.
        ControllerFixture restarted(path, due);
        QSignalSpy notices(restarted.notifications(), &Notifications::desktopNotification);
        QTRY_COMPARE(restarted.visibleProviders().size(), 2);
        QCOMPARE(notices.size(), 0);
        restarted.replaceSnapshot(snapshot(20, now.addSecs(13 * 3600)));
        QCOMPARE(notices.size(), 2);
        QCOMPARE(notices.first()[0].toString(), QString("Claude (Work) · Weekly · Unused allowance"));
        QCOMPARE(notices.last()[0].toString(), QString("ChatGPT · Weekly · Unused allowance"));
    }
    void recoveredProviderEvaluatesReminders() {
        QTemporaryDir dir;
        const auto now = QDateTime::currentDateTimeUtc();
        const QJsonObject failed{{"provider_name", "Grok"}, {"error", "Sign in to Grok again."}, {"is_success", false},
            {"needs_reauth", true}, {"buckets", QJsonArray{}}};
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(QJsonArray{failed}).toJson());
        QTRY_COMPARE(controller.providers().size(), 1);
        QSignalSpy alerts(controller.notifications(), &Notifications::desktopNotification);
        const QVariantMap window{{"count", 1}, {"valid_from", now.addSecs(-3600).toString(Qt::ISODateWithMs)},
            {"expires_at", now.addSecs(2 * 3600).toString(Qt::ISODateWithMs)}};
        const QVariantMap recovered{{"provider_name", "Grok"}, {"is_success", true}, {"needs_reauth", false},
            {"buckets", QVariantList{}}, {"usage_details", QVariantMap{{"reset_inventory",
                QVariantMap{{"state", "ok"}, {"reported_count", 1}, {"windows", QVariantList{window}}}}}}};
        auto credentials = controller.findChild<CredentialService *>(); QVERIFY(credentials);
        emit credentials->providerRecovered(recovered);
        // A browser sign-in recovered between polls is checked at once, not at the next poll.
        QCOMPARE(alerts.size(), 1);
        QVERIFY(alerts.last()[0].toString().endsWith("Banked reset expiring"));
    }
    void earlyUsageResetNotificationsObserveSnapshotsAndConnectionBaselines() {
        QTemporaryDir dir;
        class SnapshotController final : public Controller {
        public:
            using Controller::Controller;
            using Controller::acceptSnapshot;
            void refresh() override {}
        };
        const auto now = QDateTime::currentDateTimeUtc();
        auto payload = [&](double used, const QDateTime &reset) {
            auto provider = QJsonDocument::fromJson(TestUsage::snapshot()).array()[0].toObject();
            provider["buckets"] = QJsonArray{QJsonObject{{"id", "weekly"}, {"label", "Weekly"},
                {"utilization", used}, {"resets_at", reset.toString(Qt::ISODate)}}};
            return QJsonDocument(QJsonArray{provider}).toJson();
        };
        SnapshotController controller(dir.filePath("settings.json"), nullptr, false, {}, disabledCredentials(), {}, false);
        auto replaceSnapshot = [&](const QByteArray &snapshot) {
            QVariantList providers;
            QVERIFY(Usage::parse(snapshot, providers));
            controller.acceptSnapshot(providers);
        };
        QSignalSpy alerts(controller.notifications(), &Notifications::desktopNotification);
        replaceSnapshot(payload(42, now.addDays(1)));
        QCOMPARE(controller.providers().size(), 1);
        QCOMPARE(alerts.size(), 0);
        replaceSnapshot(payload(0, now.addDays(7)));
        QCOMPARE(alerts.size(), 1);
        QCOMPARE(controller.notifications()->unreadCount(), 1);
        controller.notifications()->present();
        const auto event = controller.notifications()->presented().first().toMap();
        QCOMPARE(event["kind"].toString(), "earlyUsageReset");
        QCOMPARE(event["target"].toString(), "meter_Claude_weekly");
        controller.notifications()->endPresentation();
        replaceSnapshot(payload(0, now.addDays(7)));
        QCOMPARE(alerts.size(), 1);
        replaceSnapshot(payload(42, now.addDays(1)));
        replaceSnapshot(payload(0, now.addDays(7)));
        QCOMPARE(alerts.size(), 2);
        QCOMPARE(controller.notifications()->unreadCount(), 1);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", "https://different.example.test"}, {"interval", 60}, {"notifications", true}}).isEmpty());
        QCOMPARE(controller.notifications()->unreadCount(), 0);
        QCOMPARE(alerts.size(), 2);
        replaceSnapshot(payload(42, now.addDays(1)));
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", "https://another.example.test"}, {"interval", 60}, {"notifications", true}}).isEmpty());
        replaceSnapshot(payload(0, now.addDays(7)));
        QCOMPARE(alerts.size(), 2);
        replaceSnapshot(payload(42, now.addSecs(600)));
        replaceSnapshot(payload(0, now.addDays(7)));
        QCOMPARE(alerts.size(), 2); // Scheduled reset was near, despite the new deadline.
    }
    void earlyUsageResetAfterCredentialRecovery() {
        QTemporaryDir dir;
        const auto reset = QDateTime::currentDateTimeUtc().addDays(2).toString(Qt::ISODate);
        auto provider = [&](const QString &name, double used, bool failed = false) {
            return QJsonObject{{"provider_name", name}, {"subtitle", "Sample account"},
                {"is_success", !failed}, {"needs_reauth", failed},
                {"error", failed ? QJsonValue("Sign-in expired") : QJsonValue(QJsonValue::Null)},
                {"buckets", failed ? QJsonArray{} : QJsonArray{QJsonObject{{"id", "weekly"},
                    {"label", "Weekly"}, {"utilization", used}, {"resets_at", reset}}}}};
        };
        const auto failedCursor = provider("Cursor", 0, true);
        ControllerFixture controller(dir.filePath("settings.json"),
            QJsonDocument(QJsonArray{failedCursor, provider("Grok", 24)}).toJson());
        QSignalSpy alerts(controller.notifications(), &Notifications::desktopNotification);
        QTRY_COMPARE(controller.providers().size(), 2);
        auto credentials = controller.findChild<CredentialService *>();
        QVERIFY(credentials);
        QSignalSpy recovered(credentials, &CredentialService::providerRecovered);
        QVariantList replacement;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider("Cursor", 42)}).toJson(), replacement));
        credentials->providerRecovered(replacement.first().toMap());
        QCOMPARE(recovered.size(), 1);
        const auto cursor = controller.providers().first().toMap();
        QVERIFY(cursor["is_success"].toBool());
        QCOMPARE(cursor["buckets"].toList().first().toMap()["utilization"].toDouble(), 42.0);
        QCOMPARE(alerts.size(), 0);
        controller.replaceSnapshot(QJsonDocument(QJsonArray{provider("Cursor", 0), provider("Grok", 0)}).toJson());
        QCOMPARE(alerts.size(), 2);
        controller.notifications()->present();
        const auto events = controller.notifications()->presented();
        QCOMPARE(events.size(), 2);
        QCOMPARE(events[0].toMap()["target"].toString(), "meter_Cursor_weekly");
        QCOMPARE(events[1].toMap()["target"].toString(), "meter_Grok_weekly");
        controller.refresh();
        QCOMPARE(alerts.size(), 2);
    }
    void claudeResetMetadataAndEligibilityAreReadOnly() {
        QTemporaryDir dir;
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::snapshotWithClaude(40, 60, 3, true));
        QTRY_COMPARE(controller.providers().size(), 4);
        for (const auto &value : {QJsonValue(true), QJsonValue(false), QJsonValue(QJsonValue::Null),
                                  QJsonValue("true"), QJsonValue(1), QJsonValue(QJsonObject{})}) {
            controller.replaceSnapshot(TestUsage::snapshotWithClaude(40, 60, 3, value));
            const auto credits = controller.providers().first().toMap()["rate_limit_reset_credits"].toMap();
            QVERIFY(credits.contains("usable_now"));
            QCOMPARE(credits["usable_now"].isNull(), !value.isBool());
            if (value.isBool()) QCOMPARE(credits["usable_now"].toBool(), value.toBool());
            QCOMPARE(controller.resetState("Claude")["eligible"].toBool(), value.isBool() && value.toBool());
            QCOMPARE(controller.resetState("Claude")["visible"].toBool(), value.isBool() && value.toBool());
        }
        for (const auto &used : {QPair<double, double>{95, 40}, {40, 95}, {100, 40}, {40, 100}}) {
            controller.replaceSnapshot(TestUsage::snapshotWithClaude(used.first, used.second, 3, false));
            QVERIFY(controller.resetState("Claude")["visible"].toBool());
            QVERIFY(controller.resetState("Claude")["enabled"].toBool());
            QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
        }
        controller.replaceSnapshot(TestUsage::snapshotWithClaude(100, 100, 0, true));
        QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
        QVERIFY(!controller.resetState("Claude")["visible"].toBool());
        controller.replaceSnapshot(TestUsage::snapshotWithClaude(100, 100, 3, true, "invalid"));
        QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
        QVERIFY(!controller.resetState("Claude")["visible"].toBool());
        auto readings = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(100, 100, 3, true)).array();
        auto claude = readings[0].toObject();
        for (const int skew : {-3600, 3600}) {
            claude["fetch_status"] = QJsonObject{{"fetched_at", QDateTime::currentDateTimeUtc().addSecs(skew).toString(Qt::ISODateWithMs)},
                {"credential_epoch", "sample-epoch"}, {"failure_kind", QJsonValue::Null}};
            readings[0] = claude;
            controller.replaceSnapshot(QJsonDocument(readings).toJson());
            QVERIFY(controller.resetState("Claude")["eligible"].toBool());
            QVERIFY(controller.resetState("Claude")["enabled"].toBool());
        }
        for (const bool missing : {true, false}) {
            if (missing) claude.remove("fetch_status");
            else claude["fetch_status"] = QJsonValue::Null;
            readings[0] = claude;
            controller.replaceSnapshot(QJsonDocument(readings).toJson());
            // Without a fetch anchor the options still open for information; nothing may be used.
            QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
            QVERIFY(controller.resetState("Claude")["enabled"].toBool());
        }
        claude["error"] = "Unavailable"; claude["is_success"] = false; readings[0] = claude;
        controller.replaceSnapshot(QJsonDocument(readings).toJson());
        QVERIFY(controller.providers().first().toMap()["rate_limit_reset_credits"].isNull());
        QVERIFY(!controller.resetState("Claude")["visible"].toBool());
    }
    void claudeReceiptRequiresDurableServerEvidence() {
        // Read-only: seeds a receipt file and never prepares, confirms, or submits a reset.
        QTemporaryDir dir;
        const QString settings = dir.filePath("settings.json");
        const QString fingerprint(64, QLatin1Char('b'));
        const QString receiptPath = settings + ".reset-claude-account-" + fingerprint + ".json";
        const auto submittedAt = QDateTime::currentDateTimeUtc();
        const auto baseline = submittedAt.addSecs(-3600);
        QFile receipt(receiptPath);
        QVERIFY(receipt.open(QIODevice::WriteOnly));
        QJsonObject metadata{{"request_id", QUuid::createUuid().toString(QUuid::WithoutBraces)},
            {"completed", false}, {"account_fingerprint", fingerprint}, {"provider", "Claude"},
            {"available_count", 3}, {"submitted_at", submittedAt.toString(Qt::ISODateWithMs)},
            {"reading_fetched_at", baseline.toString(Qt::ISODateWithMs)},
            {"weekly_resets_at", QJsonValue::Null}};
        const auto receiptBytes = QJsonDocument(metadata).toJson(QJsonDocument::Compact);
        QCOMPARE(receipt.write(receiptBytes), receiptBytes.size());
        receipt.close();
        const auto refused = [](const QJsonValue &fetchedAt, const QJsonArray &evidence = {}) {
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(40, 60, 3, false)).array();
            auto claude = providers[0].toObject();
            auto credits = claude["rate_limit_reset_credits"].toObject();
            if (!evidence.isEmpty()) credits["reconciled_request_ids"] = evidence;
            claude["rate_limit_reset_credits"] = credits;
            if (fetchedAt.isString()) claude["fetch_status"] = QJsonObject{{"fetched_at", fetchedAt},
                {"failure_kind", QJsonValue::Null}, {"credential_epoch", QJsonValue::Null}};
            else claude.remove("fetch_status");
            providers[0] = claude;
            return QJsonDocument(providers).toJson();
        };
        const auto fetchedAt = [&](const ControllerFixture &controller) {
            return controller.providers().first().toMap()["fetch_status"].toMap()["fetched_at"].toString();
        };

        ControllerFixture controller(settings, refused(QJsonValue::Null));
        QTRY_COMPARE(controller.providers().size(), 4);
        QTRY_COMPARE(fetchedAt(controller), QString());
        QVERIFY(QFileInfo::exists(receiptPath));
        for (const auto &stamp : {baseline, baseline.addSecs(-30), baseline.addSecs(30)}) {
            const QString older = stamp.toString(Qt::ISODateWithMs);
            controller.replaceSnapshot(refused(older));
            QTRY_COMPARE(fetchedAt(controller), older);
            QVERIFY(QFileInfo::exists(receiptPath));
            QVERIFY(controller.resetState("Claude")["awaitingUsage"].toBool());
            // A pending receipt keeps the options reachable for information only.
            QCOMPARE(controller.resetState("Claude")["phase"].toString(), QString("reconciling"));
            QVERIFY(controller.resetState("Claude")["enabled"].toBool());
            QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
        }
        // Durable request evidence is already causal, even in an old cached
        // usage snapshot. Ordinary fetch timestamps cannot replace it.
        controller.replaceSnapshot(refused(baseline.toString(Qt::ISODateWithMs), QJsonArray{metadata["request_id"]}));
        QTRY_VERIFY(!QFileInfo::exists(receiptPath));
        QVERIFY(!controller.resetState("Claude")["awaitingUsage"].toBool());
        QCOMPARE(controller.resetState("Claude")["phase"].toString(), QString("hidden"));

        metadata.remove("reading_fetched_at");
        QVERIFY(receipt.open(QIODevice::WriteOnly | QIODevice::Truncate));
        const auto legacyBytes = QJsonDocument(metadata).toJson(QJsonDocument::Compact);
        QCOMPARE(receipt.write(legacyBytes), legacyBytes.size());
        receipt.close();
        const QString newer = submittedAt.addSecs(30).toString(Qt::ISODateWithMs);
        controller.replaceSnapshot(refused(newer));
        QTRY_COMPARE(fetchedAt(controller), newer);
        QVERIFY(QFileInfo::exists(receiptPath));
        QVERIFY(controller.resetState("Claude")["awaitingUsage"].toBool());
    }
    void claudeReceiptReconciliationSnapshots_data() {
        QTest::addColumn<bool>("known");
        QTest::addColumn<int>("count");
        QTest::addColumn<bool>("usable");
        QTest::addColumn<QString>("fingerprint");
        QTest::addColumn<QString>("evidence");
        QTest::addColumn<bool>("release");
        const QString account(64, QLatin1Char('b'));
        QTest::newRow("old server zero") << true << 0 << false << account << QStringLiteral("none") << false;
        QTest::newRow("old server refusal") << true << 3 << false << account << QStringLiteral("none") << false;
        QTest::newRow("displayed three final two later two") << true << 2 << true << account << QStringLiteral("none") << false;
        QTest::newRow("unchanged") << true << 3 << true << account << QStringLiteral("none") << false;
        QTest::newRow("exact durable UUID") << true << 3 << true << account << QStringLiteral("matching") << true;
        QTest::newRow("older receipt after later request") << true << 2 << true << account << QStringLiteral("multiple") << true;
        QTest::newRow("different UUID") << true << 0 << false << account << QStringLiteral("different") << false;
        QTest::newRow("malformed evidence") << true << 0 << false << account << QStringLiteral("malformed") << false;
        QTest::newRow("unknown malformed status") << false << 0 << false << account << QStringLiteral("matching") << false;
        QTest::newRow("unbound zero") << true << 0 << false << QString() << QStringLiteral("matching") << false;
        QTest::newRow("another account zero") << true << 0 << false << QString(64, QLatin1Char('c')) << QStringLiteral("matching") << false;
    }
    void claudeReceiptReconciliationSnapshots() {
        // Read-only: seed a receipt and accept synthetic snapshots. Never
        // prepare, schedule, consume, invoke a reset route, or submit a POST.
        QFETCH(bool, known); QFETCH(int, count); QFETCH(bool, usable);
        QFETCH(QString, fingerprint); QFETCH(QString, evidence); QFETCH(bool, release);
        QTemporaryDir dir;
        const QString settings = dir.filePath("settings.json");
        const QString account(64, QLatin1Char('b'));
        const QString path = settings + ".reset-claude-account-" + account + ".json";
        const auto baseline = QDateTime::currentDateTimeUtc().addSecs(-60);
        const QString requestID = QUuid::createUuid().toString(QUuid::WithoutBraces);
        const QString differentID = QUuid::createUuid().toString(QUuid::WithoutBraces);
        const auto snapshot = [&](bool valid, int available, bool usableNow, const QString &binding, const QDateTime &at) {
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(40, 100, available, usableNow)).array();
            auto provider = providers[0].toObject();
            auto credits = provider["rate_limit_reset_credits"].toObject();
            credits["account_fingerprint"] = binding.isEmpty() ? QJsonValue(QJsonValue::Null) : QJsonValue(binding);
            if (evidence == "matching") credits["reconciled_request_ids"] = QJsonArray{requestID};
            if (evidence == "multiple") credits["reconciled_request_ids"] = QJsonArray{differentID, requestID};
            if (evidence == "different") credits["reconciled_request_ids"] = QJsonArray{differentID};
            if (evidence == "malformed") credits["reconciled_request_ids"] = QJsonArray{requestID, 7};
            provider["rate_limit_reset_credits"] = valid ? QJsonValue(credits) : QJsonValue(QJsonValue::Null);
            provider["fetch_status"] = QJsonObject{{"fetched_at", at.toString(Qt::ISODateWithMs)}};
            providers[0] = provider;
            return QJsonDocument(providers).toJson();
        };
        ControllerFixture controller(settings, snapshot(true, 3, true, account, baseline));
        QTRY_COMPARE(controller.providers().size(), 4);
        QFile receipt(path);
        QVERIFY(receipt.open(QIODevice::WriteOnly));
        const auto bytes = QJsonDocument(QJsonObject{{"request_id", requestID},
            {"completed", false}, {"provider", "Claude"}, {"account_fingerprint", account},
            {"available_count", 3}, {"reading_fetched_at", baseline.toString(Qt::ISODateWithMs)}}).toJson();
        QCOMPARE(receipt.write(bytes), bytes.size()); receipt.close();
        controller.replaceSnapshot(snapshot(known, count, usable, fingerprint, baseline.addSecs(30)));
        QCOMPARE(QFileInfo::exists(path), !release);
        if (release) {
            // Replenishment at the same count must not resurrect a retired receipt.
            controller.replaceSnapshot(snapshot(true, 3, true, account, baseline.addSecs(60)));
            QVERIFY(!controller.resetState("Claude")["awaitingUsage"].toBool());
            QVERIFY(controller.resetState("Claude")["eligible"].toBool());
        }
    }
    void claudeReconciliationEvidenceIsBoundedAndSanitized() {
        const QString id = QStringLiteral("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa");
        const auto parse = [&](const QJsonValue &evidence) {
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(100, 100, 2, true)).array();
            auto provider = providers[0].toObject();
            auto credits = provider["rate_limit_reset_credits"].toObject();
            credits["reconciled_request_ids"] = evidence;
            provider["rate_limit_reset_credits"] = credits;
            providers[0] = provider;
            QVariantList parsed;
            if (!Usage::parse(QJsonDocument(providers).toJson(), parsed)) return QVariantMap{};
            return parsed.first().toMap()["rate_limit_reset_credits"].toMap();
        };
        QCOMPARE(parse(QJsonArray{id})["reconciled_request_ids"].toStringList(), QStringList{id});
        for (const auto &invalid : {QJsonValue("uuid"), QJsonValue(QJsonArray{id, id}),
             QJsonValue(QJsonArray{id.toUpper()}), QJsonValue(QJsonArray{"not-a-uuid"}),
             QJsonValue(QJsonArray{id, QJsonValue::Null})}) {
            QVERIFY(!parse(invalid).contains("reconciled_request_ids"));
        }
        QJsonArray tooMany;
        for (int i = 0; i < 1025; ++i) tooMany.append(QUuid::createUuid().toString(QUuid::WithoutBraces));
        QVERIFY(!parse(tooMany).contains("reconciled_request_ids"));
    }
    void bankedResetMetadataIsOptionalAndSanitized() {
        auto provider = QJsonDocument::fromJson(TestUsage::snapshot()).array()[1].toObject();
        const QString fingerprint(64, QLatin1Char('a'));
        auto verify = [&](const QJsonValue &metadata, bool include, qint64 expected,
                          const QString &expectedFingerprint = {}) {
            if (include) provider["rate_limit_reset_credits"] = metadata;
            else provider.remove("rate_limit_reset_credits");
            QVariantList parsed;
            QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
            const auto normalized = parsed.first().toMap()["rate_limit_reset_credits"];
            if (expected < 0) {
                QVERIFY(normalized.isNull());
            } else {
                const auto credits = normalized.toMap();
                QCOMPARE(credits["available_count"].toLongLong(), expected);
                QCOMPARE(credits["account_fingerprint"].toString(), expectedFingerprint);
                QVERIFY(credits.contains("account_fingerprint"));
                QVERIFY(credits.contains("usable_now"));
                QVERIFY(credits["usable_now"].isNull());
                QCOMPARE(credits["account_fingerprint"].isNull(), expectedFingerprint.isEmpty());
            }
        };

        verify({}, false, -1);
        verify(QJsonValue(QJsonValue::Null), true, -1);
        verify(QJsonObject{{"available_count", 0}}, true, 0);
        verify(QJsonObject{{"available_count", 1}}, true, 1);
        verify(QJsonObject{{"available_count", 3}}, true, 3);
        verify(QJsonObject{{"available_count", 2}, {"account_fingerprint", fingerprint}}, true, 2, fingerprint);
        verify(QJsonObject{{"available_count", 2}, {"account_fingerprint", fingerprint.toUpper()}}, true, 2);
        verify(QJsonObject{{"available_count", 2}, {"account_fingerprint", fingerprint + "\n"}}, true, 2);
        verify(QJsonObject{{"available_count", 2}, {"account_fingerprint", QString(63, QLatin1Char('a'))}}, true, 2);
        verify(QJsonObject{{"available_count", 2}, {"account_fingerprint", QJsonValue(QJsonValue::Null)}}, true, 2);
        verify(QJsonObject{{"available_count", -1}}, true, -1);
        verify(QJsonObject{{"available_count", 1.5}}, true, -1);
        verify(QJsonObject{{"available_count", "2"}}, true, -1);
        verify(QJsonObject{{"available_count", 9007199254740992.0}}, true, -1);
        verify(QJsonArray{1}, true, -1);

        provider["error"] = "Unavailable";
        provider["is_success"] = false;
        verify(QJsonObject{{"available_count", 3}}, true, -1);
    }
    void claudeResetKindsAreValidatedAndSanitized() {
        const auto parse = [](const QJsonValue &kinds, bool include = true) {
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(40, 60, 3, true)).array();
            auto claude = providers[0].toObject();
            auto credits = claude["rate_limit_reset_credits"].toObject();
            if (include) credits["kinds"] = kinds;
            else credits.remove("kinds");
            claude["rate_limit_reset_credits"] = credits;
            providers[0] = claude;
            QVariantList parsed;
            if (!Usage::parse(QJsonDocument(providers).toJson(), parsed)) return QVariantMap{};
            return parsed.first().toMap()["rate_limit_reset_credits"].toMap();
        };
        const auto weekly = TestUsage::claudeResetKind("weekly", "weekly reset", 1, true,
            {"weekly", "weekly_fable"}, false, "2026-12-10T22:00:00Z");
        auto fable = TestUsage::claudeResetKind("fable", "Fable reset", 2, true,
            {"weekly_fable"}, true, QJsonValue::Null);
        fable["extra"] = "dropped";
        const auto valid = parse(QJsonArray{weekly, fable});
        QCOMPARE(valid["available_count"].toLongLong(), qint64(3));
        const auto kinds = valid["kinds"].toList();
        QCOMPARE(kinds.size(), 2);
        const auto first = kinds[0].toMap();
        QCOMPARE(first["id"].toString(), QString("weekly"));
        QCOMPARE(first["label"].toString(), QString("weekly reset"));
        QCOMPARE(first["available_count"].toLongLong(), qint64(1));
        QCOMPARE(first["usable_now"].toBool(), true);
        QCOMPARE(first["refills"].toStringList(), (QStringList{"weekly", "weekly_fable"}));
        QCOMPARE(first["gives_back_weekly"].toBool(), false);
        QCOMPARE(first["expires_at"].toString(), QString("2026-12-10T22:00:00Z"));
        const auto second = kinds[1].toMap();
        QVERIFY(!second.contains("extra"));
        QVERIFY(second["expires_at"].isNull());
        QCOMPARE(second["gives_back_weekly"].toBool(), true);
        auto absentGivesBack = TestUsage::claudeResetKind("session", "5-hour reset", 1, true, {"session"});
        absentGivesBack.remove("gives_back_weekly");
        const auto defaulted = parse(QJsonArray{absentGivesBack})["kinds"].toList().first().toMap();
        QCOMPARE(defaulted["gives_back_weekly"].toBool(), false);

        for (const auto &value : {QJsonValue(QJsonValue::Null), QJsonValue(QJsonObject{}),
                 QJsonValue("kinds"), QJsonValue(3)}) {
            const auto credits = parse(value);
            QVERIFY(credits.contains("kinds"));
            QVERIFY(credits["kinds"].isNull());
            QCOMPARE(credits["available_count"].toLongLong(), qint64(3));
        }
        QVERIFY(parse(QJsonValue::Null, false)["kinds"].isNull());
        QCOMPARE(parse(QJsonArray{})["kinds"].toList().size(), 0);

        QJsonArray tooMany;
        for (int i = 0; i < 9; ++i)
            tooMany.append(TestUsage::claudeResetKind(QString("kind_%1").arg(i), "kind", 1, true, {}));
        QVERIFY(parse(tooMany)["kinds"].isNull());

        QJsonArray thirteenRefills;
        for (int i = 0; i < 13; ++i) thirteenRefills.append(QString("refill_%1").arg(i));
        const QJsonArray entries{
            QJsonObject{{"id", "Upper"}, {"label", "x"}, {"available_count", 1}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", QString(33, 'a')}, {"label", "x"}, {"available_count", 1}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", ""}, {"available_count", 1}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", QString(65, 'a')}, {"available_count", 1}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", -1}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 1.5}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 9007199254740992.0}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", "1"}, {"usable_now", true}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 1}, {"usable_now", "yes"}, {"refills", QJsonArray{}}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 1}, {"usable_now", true}, {"refills", "weekly"}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 1}, {"usable_now", true}, {"refills", thirteenRefills}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 1}, {"usable_now", true}, {"refills", QJsonArray{"Weekly"}}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 1}, {"usable_now", true}, {"refills", QJsonArray{}}, {"gives_back_weekly", "yes"}},
            QJsonObject{{"id", "ok"}, {"label", "x"}, {"available_count", 1}, {"usable_now", true}, {"refills", QJsonArray{}}, {"expires_at", 3}},
            QJsonValue("not an object")
        };
        for (const auto &entry : entries) {
            const auto credits = parse(QJsonArray{entry});
            QVERIFY(credits["kinds"].isNull());
            QCOMPARE(credits["available_count"].toLongLong(), qint64(3));
            QVERIFY(credits.contains("account_fingerprint"));
        }
        const auto duplicate = parse(QJsonArray{weekly, weekly});
        QVERIFY(duplicate["kinds"].isNull());
        QCOMPARE(duplicate["available_count"].toLongLong(), qint64(3));
    }
    void resetAutomationIsValidatedAndSanitized() {
        const auto parse = [](const QJsonValue &value, bool include = true) {
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(40, 60, 3, true)).array();
            auto claude = providers[0].toObject();
            if (include) claude["reset_automation"] = value; else claude.remove("reset_automation");
            providers[0] = claude;
            QVariantList parsed;
            if (!Usage::parse(QJsonDocument(providers).toJson(), parsed)) return QVariant{};
            return parsed.first().toMap()["reset_automation"];
        };
        const QString fingerprint(64, QLatin1Char('a'));
        const QJsonObject event{{"at", "2026-11-11T12:00:00Z"}, {"event", "requested"},
            {"outcome", QJsonValue::Null}, {"reason", QJsonValue::Null}, {"kind", "weekly"},
            {"extra", "dropped"}};
        const QJsonObject valid{{"armed", true}, {"armed_at", "2026-11-11T12:00:00Z"},
            {"window_ends_at", "2026-11-13T12:00:00Z"}, {"kinds", QJsonArray{"weekly", "fable"}},
            {"account_fingerprint", fingerprint}, {"last_event", event}, {"extra", "dropped"}};
        const auto normalized = parse(valid).toMap();
        QVERIFY(normalized["armed"].toBool());
        QCOMPARE(normalized["armed_at"].toString(), QString("2026-11-11T12:00:00Z"));
        QCOMPARE(normalized["window_ends_at"].toString(), QString("2026-11-13T12:00:00Z"));
        QCOMPARE(normalized["kinds"].toStringList(), (QStringList{"weekly", "fable"}));
        QCOMPARE(normalized["account_fingerprint"].toString(), fingerprint);
        const auto last = normalized["last_event"].toMap();
        QCOMPARE(last["event"].toString(), QString("requested"));
        QVERIFY(last["outcome"].isNull() && last["reason"].isNull());
        QCOMPARE(last["kind"].toString(), QString("weekly"));
        QVERIFY(!normalized.contains("extra") && !last.contains("extra"));
        // Absent, null, or non-object state means automation is unavailable.
        QVERIFY(parse(QJsonValue(), false).isNull());
        for (const auto &value : {QJsonValue(QJsonValue::Null), QJsonValue(QJsonArray{}),
                 QJsonValue("armed"), QJsonValue(3), QJsonValue(true)})
            QVERIFY(parse(value).isNull());
        for (const auto &value : {
                 QJsonObject{},
                 QJsonObject{{"armed", "yes"}},
                 QJsonObject{{"armed", true}, {"armed_at", 3}},
                 QJsonObject{{"armed", true}, {"window_ends_at", true}},
                 QJsonObject{{"armed", true}, {"kinds", "weekly"}},
                 QJsonObject{{"armed", true}, {"kinds", QJsonObject{}}},
                 QJsonObject{{"armed", true}, {"kinds", QJsonArray{"Upper"}}},
                 QJsonObject{{"armed", true}, {"kinds", QJsonArray{QString(33, 'a')}}},
                 QJsonObject{{"armed", true}, {"kinds", QJsonArray{3}}},
                 QJsonObject{{"armed", true}, {"account_fingerprint", fingerprint.toUpper()}},
                 QJsonObject{{"armed", true}, {"account_fingerprint", fingerprint.left(63)}},
                 QJsonObject{{"armed", true}, {"account_fingerprint", 3}},
                 QJsonObject{{"armed", true}, {"last_event", "requested"}},
                 QJsonObject{{"armed", true}, {"last_event", QJsonObject{{"event", "requested"}}}},
                 QJsonObject{{"armed", true}, {"last_event", QJsonObject{{"at", 3}, {"event", "requested"}}}},
                 QJsonObject{{"armed", true}, {"last_event", QJsonObject{{"at", "now"}, {"event", "spent"}}}},
                 QJsonObject{{"armed", true}, {"last_event", QJsonObject{{"at", "now"}, {"event", "completed"}, {"outcome", 3}}}},
                 QJsonObject{{"armed", true}, {"last_event", QJsonObject{{"at", "now"}, {"event", "failed"}, {"reason", 3}}}},
                 QJsonObject{{"armed", true}, {"last_event", QJsonObject{{"at", "now"}, {"event", "canceled"}, {"kind", 3}}}},
             })
            QVERIFY2(parse(value).isNull(), qPrintable(QJsonDocument(QJsonObject{{"value", value}}).toJson()));
        QJsonArray nine;
        for (int i = 0; i < 9; ++i) nine.append(QString("kind_%1").arg(i));
        QVERIFY(parse(QJsonObject{{"armed", false}, {"kinds", nine}}).isNull());
        // Optional keys normalize to null, and unknown keys never survive.
        const auto minimal = parse(QJsonObject{{"armed", false}, {"extra", "dropped"}}).toMap();
        QVERIFY(!minimal["armed"].toBool());
        QVERIFY(minimal["armed_at"].isNull() && minimal["window_ends_at"].isNull());
        QVERIFY(minimal["kinds"].isNull() && minimal["account_fingerprint"].isNull());
        QVERIFY(minimal["last_event"].isNull());
        QVERIFY(!minimal.contains("extra"));
    }
    void serverAutomationDrivesTheResetActionWithoutLocalState() {
        const QString fingerprint(64, QLatin1Char('b'));
        const auto snapshot = [&](const QJsonValue &automation, bool failed = false) {
            // Arming Claude requires at least one listed kind, so the supported
            // reading carries one; arm and cancel still come only from the server.
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaudeKinds(100, 100,
                {TestUsage::claudeResetKind("weekly", "weekly", 3, true, {"weekly"})})).array();
            auto claude = providers[0].toObject();
            if (automation.isUndefined()) claude.remove("reset_automation");
            else claude["reset_automation"] = automation;
            if (failed) {
                claude["is_success"] = false; claude["error"] = "Unavailable";
                claude["buckets"] = QJsonArray{};
            }
            providers[0] = claude;
            return QJsonDocument(providers).toJson();
        };
        const QJsonObject armed{{"armed", true}, {"armed_at", "2026-11-11T12:00:00Z"},
            {"window_ends_at", "2026-11-13T12:00:00Z"}, {"kinds", QJsonArray{"weekly"}},
            {"account_fingerprint", fingerprint},
            {"last_event", QJsonObject{{"at", "2026-11-11T12:00:00Z"}, {"event", "requested"},
                {"outcome", QJsonValue::Null}, {"reason", QJsonValue::Null}, {"kind", "weekly"}}}};
        QTemporaryDir dir;
        ControllerFixture unsupported(dir.filePath("settings.json"), snapshot(QJsonValue()));
        QTRY_COMPARE(unsupported.providers().size(), 4);
        QVERIFY(unsupported.prepareReset("Claude"));
        auto action = unsupported.resetAction();
        QVERIFY(!action["canSchedule"].toBool());
        QCOMPARE(action["automaticReason"].toString(), QString("Update the server to use automatic resets."));
        QCOMPARE(action["phase"].toString(), QString("choices"));
        unsupported.cancelResetConfirmation();
        ControllerFixture supported(dir.filePath("supported.json"),
            snapshot(QJsonObject{{"armed", false}}));
        QTRY_COMPARE(supported.providers().size(), 4);
        QVERIFY(supported.prepareReset("Claude"));
        action = supported.resetAction();
        QVERIFY(action["canSchedule"].toBool());
        QVERIFY(!action["automatic"].toBool());
        supported.cancelResetConfirmation();
        ControllerFixture arm(dir.filePath("armed.json"), snapshot(armed));
        QTRY_COMPARE(arm.providers().size(), 4);
        QVERIFY(arm.prepareReset("Claude"));
        action = arm.resetAction();
        QVERIFY(action["automatic"].toBool());
        QCOMPARE(action["phase"].toString(), QString("armed"));
        QVERIFY(action["canCancel"].toBool());
        QVERIFY(!action["canSchedule"].toBool());
        QCOMPARE(action["automaticKinds"].toStringList(), QStringList{"weekly"});
        QCOMPARE(action["windowEndsAt"].toString(), QString("2026-11-13T12:00:00Z"));
        QVERIFY(action["requested"].toBool());
        QCOMPARE(action["lastEvent"].toMap()["kind"].toString(), QString("weekly"));
        ControllerFixture paused(dir.filePath("paused.json"), snapshot(armed, true));
        QTRY_COMPARE(paused.providers().size(), 4);
        QVERIFY(paused.prepareReset("Claude"));
        action = paused.resetAction();
        QCOMPARE(action["phase"].toString(), QString("paused"));
        QVERIFY(action["canCancel"].toBool());
        QVERIFY(action["automatic"].toBool());
        ControllerFixture completed(dir.filePath("completed.json"),
            snapshot(QJsonObject{{"armed", false},
                {"last_event", QJsonObject{{"at", "2026-11-11T13:00:00Z"}, {"event", "completed"},
                    {"outcome", "reset"}, {"reason", QJsonValue::Null}, {"kind", "weekly"}}}}));
        QTRY_COMPARE(completed.providers().size(), 4);
        QVERIFY(completed.prepareReset("Claude"));
        action = completed.resetAction();
        QVERIFY(!action["requested"].toBool());
        QCOMPARE(action["lastEvent"].toMap()["event"].toString(), QString("completed"));
    }
    void claudeResetKindsGateSelectionWithoutSpending() {
        QTemporaryDir dir;
        const QJsonArray kinds{
            TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly", "weekly_fable"}),
            TestUsage::claudeResetKind("fable", "Fable reset", 2, true, {"weekly_fable"}, true)};
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::snapshotWithClaudeKinds(40, 60, kinds));
        QTRY_COMPARE(controller.providers().size(), 4);
        const auto credits = controller.providers().first().toMap()["rate_limit_reset_credits"].toMap();
        QCOMPARE(credits["kinds"].toList().size(), 2);
        QVERIFY(controller.resetState("Claude")["visible"].toBool());
        QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
        // Opening the options is read-only; it only binds the dialog identity.
        QVERIFY(controller.prepareReset("Claude"));
        auto action = controller.resetAction();
        QCOMPARE(action["provider"].toString(), QString("Claude"));
        QCOMPARE(action["kinds"].toList().size(), 2);
        QCOMPARE(action["selectedKind"].toString(), QString());
        QCOMPARE(action["useNowReason"].toString(), QString("Choose which banked reset to use now."));
        // "Any matching reset" is the default automatic choice for several kinds.
        QVERIFY(action["automaticReason"].toString().isEmpty());
        QCOMPARE(action["automaticEffect"].toString(),
            QString("The matching reset is used at whichever limit is reached."));
        QVERIFY(!action["canConfirm"].toBool());
        QVERIFY(action["canSchedule"].toBool());
        QVERIFY(controller.selectResetKind("fable"));
        action = controller.resetAction();
        QCOMPARE(action["selectedKind"].toString(), QString("fable"));
        QCOMPARE(action["selectedKindTrigger"].toString(), QString("Used when Weekly or Fable reaches 100%"));
        QCOMPARE(action["automaticEffect"].toString(), QString("Used when Weekly or Fable reaches 100%"));
        QVERIFY(controller.resetState("Claude")["eligible"].toBool());
        // "Any matching reset" can be chosen again and restores the any state.
        QVERIFY(controller.selectResetKind(""));
        action = controller.resetAction();
        QCOMPARE(action["selectedKind"].toString(), QString());
        QCOMPARE(action["automaticEffect"].toString(),
            QString("The matching reset is used at whichever limit is reached."));
        QVERIFY(action["automaticReason"].toString().isEmpty());
        QVERIFY(action["canSchedule"].toBool());
        QVERIFY(controller.selectResetKind("fable"));
        QVERIFY(!controller.selectResetKind("missing"));
        QCOMPARE(controller.resetAction()["selectedKind"].toString(), QString("fable"));
        controller.cancelResetConfirmation();
        QCOMPARE(controller.resetAction()["selectedKind"].toString(), QString());
        // A choice that leaves the reading is never replaced by another kind,
        // even when only one kind remains.
        QVERIFY(controller.selectResetKind("fable"));
        controller.replaceSnapshot(TestUsage::snapshotWithClaudeKinds(40, 60,
            QJsonArray{TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly"})}));
        QTRY_COMPARE(controller.resetAction()["kinds"].toList().size(), 1);
        action = controller.resetAction();
        QCOMPARE(action["selectedKind"].toString(), QString());
        QVERIFY(action["selectedKindMissing"].toBool());
        QVERIFY(!action["canConfirm"].toBool());
        QVERIFY(!action["canSchedule"].toBool());
        QVERIFY(action["automaticEffect"].toString().isEmpty());
        QCOMPARE(action["useNowReason"].toString(),
            QString("The banked reset you chose is no longer available. Choose a banked reset again."));
        QCOMPARE(action["automaticReason"].toString(), action["useNowReason"].toString());
        QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
        // Choosing any row, including "Any matching reset", clears it.
        QVERIFY(controller.selectResetKind(""));
        QVERIFY(!controller.resetAction()["selectedKindMissing"].toBool());
        QCOMPARE(controller.resetAction()["selectedKind"].toString(), QString("weekly"));
        // Closing the options drops the stale choice; with no choice at all,
        // a sole kind is preselected.
        controller.cancelResetConfirmation();
        QCOMPARE(controller.resetAction()["selectedKind"].toString(), QString("weekly"));
        QVERIFY(controller.resetState("Claude")["eligible"].toBool());
        // Legacy readings keep the top-level flag and no kind selection.
        controller.replaceSnapshot(TestUsage::snapshotWithClaude(40, 60, 3, true));
        QTRY_COMPARE(controller.resetAction()["kinds"].toList().size(), 0);
        QCOMPARE(controller.resetAction()["selectedKind"].toString(), QString());
        QCOMPARE(controller.resetAction()["kindsKnown"].toBool(), false);
        QVERIFY(controller.resetState("Claude")["eligible"].toBool());
    }
    void claudeResetKindMissingChoiceNeverWidens() {
        QTemporaryDir dir;
        const auto weekly = TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly"});
        const auto fable = TestUsage::claudeResetKind("fable", "Fable reset", 2, true, {"weekly_fable"}, true);
        const auto session = TestUsage::claudeResetKind("session", "5-hour reset", 1, true, {"session"});
        const QString missingReason =
            QString("The banked reset you chose is no longer available. Choose a banked reset again.");
        ControllerFixture controller(dir.filePath("settings.json"),
            TestUsage::snapshotWithClaudeKinds(95, 95, QJsonArray{weekly, fable}));
        QTRY_COMPARE(controller.providers().size(), 4);
        QVERIFY(controller.prepareReset("Claude"));
        QVERIFY(controller.selectResetKind("fable"));
        // The chosen kind leaves with one kind remaining: neither action
        // silently widens to the kind nobody chose.
        controller.replaceSnapshot(TestUsage::snapshotWithClaudeKinds(95, 95, QJsonArray{weekly}));
        QTRY_COMPARE(controller.resetAction()["kinds"].toList().size(), 1);
        auto action = controller.resetAction();
        QVERIFY(action["selectedKindMissing"].toBool());
        QCOMPARE(action["selectedKind"].toString(), QString());
        QVERIFY(!action["canConfirm"].toBool());
        QVERIFY(!action["canSchedule"].toBool());
        QVERIFY(action["automaticEffect"].toString().isEmpty());
        QCOMPARE(action["useNowReason"].toString(), missingReason);
        QCOMPARE(action["automaticReason"].toString(), missingReason);
        QVERIFY(!controller.resetState("Claude")["eligible"].toBool());
        // The same holds with several kinds remaining; choosing a listed
        // row, or "Any matching reset", clears the missing state.
        controller.replaceSnapshot(TestUsage::snapshotWithClaudeKinds(95, 95, QJsonArray{weekly, session}));
        QTRY_COMPARE(controller.resetAction()["kinds"].toList().size(), 2);
        action = controller.resetAction();
        QVERIFY(action["selectedKindMissing"].toBool());
        QCOMPARE(action["selectedKind"].toString(), QString());
        QVERIFY(!action["canConfirm"].toBool());
        QVERIFY(!action["canSchedule"].toBool());
        QCOMPARE(action["automaticReason"].toString(), missingReason);
        QVERIFY(controller.selectResetKind("weekly"));
        QVERIFY(!controller.resetAction()["selectedKindMissing"].toBool());
        QCOMPARE(controller.resetAction()["selectedKind"].toString(), QString("weekly"));
        // Choosing the any row again is a real choice, not the stale kind.
        controller.replaceSnapshot(TestUsage::snapshotWithClaudeKinds(95, 95, QJsonArray{weekly, fable}));
        QTRY_COMPARE(controller.resetAction()["kinds"].toList().size(), 2);
        QVERIFY(controller.selectResetKind(""));
        action = controller.resetAction();
        QVERIFY(!action["selectedKindMissing"].toBool());
        QCOMPARE(action["selectedKind"].toString(), QString());
        QCOMPARE(action["automaticEffect"].toString(),
            QString("The matching reset is used at whichever limit is reached."));
        QVERIFY(action["canSchedule"].toBool());
        controller.cancelResetConfirmation();
    }
    void claudeResetKindNextGrantIsOptionalAndBounded() {
        const auto parse = [](const QJsonValue &next, bool include = true) {
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(40, 60, 3, true)).array();
            auto claude = providers[0].toObject();
            auto credits = claude["rate_limit_reset_credits"].toObject();
            auto kind = TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly"});
            if (include) kind["next"] = next; else kind.remove("next");
            credits["kinds"] = QJsonArray{kind};
            claude["rate_limit_reset_credits"] = credits;
            providers[0] = claude;
            QVariantList parsed;
            if (!Usage::parse(QJsonDocument(providers).toJson(), parsed)) return QVariantMap{};
            return parsed.first().toMap()["rate_limit_reset_credits"].toMap();
        };
        const auto grant = [&](const QJsonValue &value) {
            return parse(value)["kinds"].toList().first().toMap()["next"];
        };
        // A valid object keeps only its two known keys.
        const auto valid = grant(QJsonObject{{"label", "One full limit reset (November 2026)"},
            {"expires_at", "2026-12-10T22:00:00Z"}, {"extra", "dropped"}}).toMap();
        QCOMPARE(valid["label"].toString(), QString("One full limit reset (November 2026)"));
        QCOMPARE(valid["expires_at"].toString(), QString("2026-12-10T22:00:00Z"));
        QVERIFY(!valid.contains("extra"));
        // An empty label is allowed; an absent expiry normalizes to null.
        const auto empty = grant(QJsonObject{{"label", ""}}).toMap();
        QCOMPARE(empty["label"].toString(), QString());
        QVERIFY(empty["expires_at"].isNull());
        // 200 code points is the ceiling; one more is malformed.
        QCOMPARE(grant(QJsonObject{{"label", QString(200, 'a')}}).toMap()["label"].toString(),
            QString(200, 'a'));
        // Absent or null metadata never invalidates the kind list or the count.
        const auto absent = parse(QJsonValue(), false);
        QCOMPARE(absent["kinds"].toList().size(), 1);
        QVERIFY(absent["kinds"].toList().first().toMap()["next"].isNull());
        QCOMPARE(absent["available_count"].toLongLong(), qint64(3));
        QVERIFY(grant(QJsonValue(QJsonValue::Null)).isNull());
        const QList<QJsonValue> malformed{
            QJsonValue("label"), QJsonValue(3), QJsonValue(true), QJsonValue(QJsonArray{}),
            QJsonObject{}, QJsonObject{{"label", 3}}, QJsonObject{{"label", QJsonValue::Null}},
            QJsonObject{{"label", QString(201, 'a')}},
            QJsonObject{{"label", "x"}, {"expires_at", 3}},
            QJsonObject{{"label", "x"}, {"expires_at", true}},
            QJsonObject{{"label", "x"}, {"expires_at", QJsonObject{}}}};
        for (const auto &value : malformed) {
            const auto credits = parse(value);
            QVERIFY2(!credits.isEmpty(), "a malformed grant must not invalidate the reading");
            QCOMPARE(credits["kinds"].toList().size(), 1);
            const auto nextValue = credits["kinds"].toList().first().toMap()["next"];
            QVERIFY2(nextValue.isNull(), "a malformed grant normalizes to null");
            QCOMPARE(credits["available_count"].toLongLong(), qint64(3));
        }
    }
    void resetKindContentServesAnyProviderRow() {
        QTemporaryDir dir;
        const QJsonArray kinds{
            TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly", "weekly_fable"}, false,
                "2026-12-10T22:00:00Z"),
            TestUsage::claudeResetKind("fable", "Fable reset", 2, true, {"weekly_fable"}, true)};
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::snapshotWithClaudeKinds(40, 60, kinds));
        QTRY_COMPARE(controller.providers().size(), 4);
        const auto content = controller.resetKindContent("Claude");
        QCOMPARE(content["countText"].toString(), QString("1 weekly reset · 2 Fable resets"));
        QVERIFY(content["details"].toString().contains("Refills Weekly and Fable"));
        QVERIFY(content["details"].toString().contains("Returns what Fable used to your weekly limit"));
        QVERIFY(content["details"].toString().contains("Expires "));
        // The options map carries grant wording only for a kind that has one.
        auto granted = kinds;
        auto first = granted[0].toObject();
        first["next"] = QJsonObject{{"label", "One full limit reset (November 2026)"},
            {"expires_at", "2026-12-10T22:00:00Z"}};
        granted[0] = first;
        controller.replaceSnapshot(TestUsage::snapshotWithClaudeKinds(40, 60, granted));
        QVERIFY(controller.prepareReset("Claude"));
        auto action = controller.resetAction();
        const auto weekly = action["kinds"].toList().first().toMap();
        QVERIFY(weekly["nextText"].toString().startsWith("Next: "));
        QVERIFY(weekly["nextText"].toString().contains("One full limit reset (November 2026)"));
        QVERIFY(action["useNowGrant"].toString().isEmpty());
        QVERIFY(controller.selectResetKind("weekly"));
        action = controller.resetAction();
        QVERIFY(action["useNowGrant"].toString().startsWith("Uses "));
        QVERIFY(action["useNowGrant"].toString().contains("One full limit reset (November 2026)"));
        controller.cancelResetConfirmation();
        // A multi-account row serves its own reading, though it has no action.
        QTemporaryDir workDir;
        auto rows = QJsonDocument::fromJson(TestUsage::snapshotWithClaudeKinds(40, 60, kinds)).array();
        auto work = rows[0].toObject();
        work["provider_name"] = "Claude (Work)";
        work["provider_type"] = "Claude";
        work["account"] = QJsonObject{{"id", "work"}, {"label", "Work"}};
        rows[0] = work;
        ControllerFixture multi(workDir.filePath("settings.json"), QJsonDocument(rows).toJson());
        QTRY_COMPARE(multi.providers().size(), 4);
        const auto row = multi.resetKindContent("Claude (Work)");
        QCOMPARE(row["countText"].toString(), QString("1 weekly reset · 2 Fable resets"));
        QVERIFY(row["details"].toString().contains("Refills Weekly and Fable"));
    }
    void malformedMeters() {
        auto list = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        auto p = list[0].toObject(); auto buckets = p["buckets"].toArray(); auto b = buckets[0].toObject();
        for (const QJsonValue value : {QJsonValue(-1), QJsonValue(101), QJsonValue("40"), QJsonValue(QJsonValue::Null)}) {
            b["utilization"] = value; buckets[0] = b; p["buckets"] = buckets; list[0] = p;
            QVariantList result; QVERIFY(!Usage::parse(QJsonDocument(list).toJson(), result));
        }
    }
    void acceptsTwelveMetersAndRetainsPriorAfterThirteen() {
        QJsonArray buckets;
        for (int i = 0; i < 12; ++i) {
            buckets.append(QJsonObject{{"id", QString("custom_%1").arg(i)},
                {"label", QString("測定 %1").arg(i)}, {"utilization", i * 8.0},
                {"resets_at", QJsonValue::Null},
                {"status_text", i == 11 ? QJsonValue("請求 status") : QJsonValue(QJsonValue::Null)}});
        }
        QJsonObject provider{{"provider_name", "Claude"}, {"is_success", true},
            {"error", QJsonValue::Null}, {"needs_reauth", false}, {"reauth_command", QJsonValue::Null}, {"buckets", buckets}};
        QVariantList parsed;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
        QCOMPARE(parsed.first().toMap()["buckets"].toList().size(), 12);
        const auto prior = parsed;
        buckets.append(QJsonObject{{"id", "thirteenth"}, {"label", "Too many"}, {"utilization", 1},
            {"resets_at", QJsonValue::Null}, {"status_text", QJsonValue::Null}});
        provider["buckets"] = buckets;
        QVERIFY(!Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
        QCOMPARE(parsed, prior);
    }
    void legacyAndErrors() {
        auto p = QJsonDocument::fromJson(TestUsage::snapshot()).array()[0].toObject();
        p.remove("buckets"); p["current"] = QJsonObject{{"utilization", 0}, {"resets_at", QJsonValue::Null}};
        p["primary_label"] = "Session"; p["show_secondary"] = false;
        QVariantList result; QVERIFY(Usage::parse(QJsonDocument(QJsonArray{p}).toJson(), result));
        QCOMPARE(result.size(), 1);
        QCOMPARE(result[0].toMap()["buckets"].toList().size(), 1);
        QCOMPARE(result[0].toMap()["buckets"].toList()[0].toMap()["utilization"].toDouble(), 0.0);
        p["error"] = "Unavailable"; p["is_success"] = false; p["current"] = QJsonValue::Null;
        QVERIFY(Usage::parse(QJsonDocument(QJsonArray{p}).toJson(), result)); QVERIFY(result[0].toMap()["buckets"].toList().isEmpty());
        p["is_success"] = true; QVERIFY(!Usage::parse(QJsonDocument(QJsonArray{p}).toJson(), result));
    }
    void preservesVariableMetersAndHeaderStatus() {
        auto data = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        auto cursor = data[2].toObject();
        auto buckets = cursor["buckets"].toArray();
        for (int i = 0; i < buckets.size(); ++i) { auto b = buckets[i].toObject(); b["status_text"] = QJsonValue::Null; buckets[i] = b; }
        cursor["buckets"] = buckets;
        cursor["primary_status_text"] = "$38 / $50 this cycle";
        cursor["secondary_status_text"] = "On-demand enabled";
        data[2] = cursor;
        QVariantList result; QVERIFY(Usage::parse(QJsonDocument(data).toJson(), result));
        const QList<int> expectedCounts {3, 2, 4, 1};
        for (int i = 0; i < result.size(); ++i) QCOMPARE(result[i].toMap()["buckets"].toList().size(), expectedCounts[i]);
        const auto rows = result[2].toMap()["buckets"].toList();
        QVERIFY(rows[0].toMap()["status_text"].toString().isEmpty());
        QCOMPARE(rows[1].toMap()["label"].toString(), QString("Other Models"));
        QCOMPARE(rows[1].toMap()["status_text"].toString(), QString("$38 / $50 this cycle"));
        QCOMPARE(rows[2].toMap()["id"].toString(), QString("weekly_grok_bot"));
        QCOMPARE(rows[3].toMap()["status_text"].toString(), QString("On-demand enabled"));
    }
    void endpoints() {
        QCOMPARE(Usage::endpoint("http://usage.example.test:7823/").toString(), "http://usage.example.test:7823/api/v1/usage");
        QCOMPARE(Usage::endpoint("https://example.org/prefix/").toString(), "https://example.org/prefix/api/v1/usage");
        for (auto url : {"ftp://example.org", "http://user:secret@server", "http://", "https://server/?token=x", "https://server/#x"}) QVERIFY(Usage::endpoint(url).isEmpty());
    }
    void pacingWindowsAndDirection() {
        const auto now = QDateTime::fromString("2026-09-07T12:00:00Z", Qt::ISODate);
        QVariantMap bucket{{"id", "session"}, {"label", "5-Hour"}, {"utilization", 60},
            {"resets_at", now.addSecs(9000).toString(Qt::ISODate)}};
        auto pace = Usage::pacing("Claude", bucket, now);
        QCOMPARE(pace["expected"].toDouble(), 50.0);
        QCOMPARE(pace["label"].toString(), QString("30m ahead of pace"));
        QVERIFY(pace["over"].toBool());
        bucket["utilization"] = 34;
        pace = Usage::pacing("Codex", bucket, now);
        QCOMPARE(pace["label"].toString(), QString("48m behind pace"));
        bucket["utilization"] = 50;
        QCOMPARE(Usage::pacing("Codex", bucket, now)["label"].toString(), QString("On pace"));
        bucket["id"] = "weekly_grok_bot";
        bucket["resets_at"] = now.addSecs(7 * 86400 / 2).toString(Qt::ISODate);
        QCOMPARE(Usage::pacing("Cursor", bucket, now)["expected"].toDouble(), 50.0);
        bucket["id"] = "plan";
        bucket["resets_at"] = now.addDays(15).toString(Qt::ISODate);
        QCOMPARE(Usage::pacing("Cursor", bucket, now)["expected"].toDouble(), 50.0);
        bucket["id"] = "session"; bucket["label"] = "Weekly";
        bucket["resets_at"] = now.addSecs(7 * 86400 / 2).toString(Qt::ISODate);
        QCOMPARE(Usage::pacing("Claude", bucket, now)["expected"].toDouble(), 50.0);
    }
    void reportedPeriodsOverrideEstimatesAndBoundNotches() {
        const auto start = QDateTime::fromString("2026-02-01T00:00:00Z", Qt::ISODate);
        const auto end = start.addDays(28);
        QVariantMap bucket{{"id", "api"}, {"utilization", 50},
            {"starts_at", start.toString(Qt::ISODate)}, {"resets_at", end.toString(Qt::ISODate)}};
        const auto half = start.addDays(14);
        QCOMPARE(Usage::pacing("Cursor", bucket, half)["expected"].toDouble(), 50.0);
        QCOMPARE(Usage::pacing("Cursor", bucket, half)["label"].toString(), QString("On pace"));
        QVERIFY(Usage::pacing("Cursor", bucket, half)["detail"].toString().contains("provider-reported"));
        QCOMPARE(Usage::notches("Cursor", bucket).size(), 3);
        QVERIFY(!Usage::pacing("Cursor", bucket, start.addSecs(-1))["available"].toBool());
        for (const auto &provider : {QString("Grok"), QString("Cursor")}) {
            bucket["id"] = "weekly";
            bucket["resets_at"] = start.addDays(6).toString(Qt::ISODate);
            QCOMPARE(Usage::pacing(provider, bucket, start.addDays(3))["expected"].toDouble(), 50.0);
            QCOMPARE(Usage::notches(provider, bucket).size(), 5);
        }
        bucket["id"] = "api"; bucket["resets_at"] = end.toString(Qt::ISODate);
        for (const QString invalid : {QString(), QString("invalid"), end.toString(Qt::ISODate), end.addDays(1).toString(Qt::ISODate), start.addYears(-2).toString(Qt::ISODate)}) {
            bucket["starts_at"] = invalid;
            QCOMPARE(Usage::period("Cursor", bucket)["seconds"].toLongLong(), 30LL * 86400);
            QCOMPARE(Usage::notches("Cursor", bucket).size(), 4);
        }
    }
    void optionalBillingMetadataNeverBreaksOlderSnapshots() {
        auto provider = QJsonDocument::fromJson(TestUsage::snapshot()).array()[2].toObject();
        auto bucket = provider["buckets"].toArray()[1].toObject();
        bucket["resets_at"] = "2026-03-01T00:00:00Z";
        const auto verify = [&](const QJsonValue &start, const QJsonValue &detail, bool valid) {
            bucket["starts_at"] = start; bucket["detail_text"] = detail;
            provider["buckets"] = QJsonArray{bucket};
            QVariantList parsed;
            QVERIFY(Usage::parse(QJsonDocument(QJsonArray{provider}).toJson(), parsed));
            const auto normalized = parsed[0].toMap()["buckets"].toList()[0].toMap();
            QCOMPARE(!normalized["starts_at"].isNull(), valid);
            QCOMPARE(!normalized["detail_text"].isNull(), valid);
            QCOMPARE(normalized["utilization"], bucket["utilization"].toVariant());
        };
        verify("2026-02-01T00:00:00Z", "Plan remaining: 25", true);
        verify(QJsonValue::Null, QJsonValue::Null, false);
        verify(12, QJsonArray{}, false);
        verify("invalid", QString(4097, 'x'), false);
        verify("2026-03-01T00:00:00Z", false, false);
    }
    void pacingTimeOffsets_data() {
        QTest::addColumn<QString>("provider");
        QTest::addColumn<QString>("id");
        QTest::addColumn<qint64>("duration");
        QTest::addColumn<qint64>("offsetSeconds");
        QTest::addColumn<QString>("label");
        QTest::newRow("session-ahead") << "Claude" << "session" << qint64(18000) << qint64(1800) << "30m ahead of pace";
        QTest::newRow("weekly-same-ten-points") << "Codex" << "weekly" << qint64(604800) << qint64(60480) << "16h 48m ahead of pace";
        QTest::newRow("hour-only") << "Codex" << "session" << qint64(18000) << qint64(3600) << "1h ahead of pace";
        QTest::newRow("behind") << "Claude" << "session" << qint64(18000) << qint64(-5400) << "1h 30m behind pace";
        QTest::newRow("days") << "Cursor" << "plan" << qint64(2592000) << qint64(-194400) << "2d 6h behind pace";
        QTest::newRow("day-only") << "Codex" << "weekly" << qint64(604800) << qint64(86400) << "1d ahead of pace";
        QTest::newRow("zero") << "Claude" << "session" << qint64(18000) << qint64(0) << "On pace";
        QTest::newRow("tolerance-ahead") << "Claude" << "session" << qint64(18000) << qint64(59) << "On pace";
        QTest::newRow("tolerance-behind") << "Codex" << "weekly" << qint64(604800) << qint64(-59) << "On pace";
        QTest::newRow("minute-boundary") << "Codex" << "weekly" << qint64(604800) << qint64(60) << "1m ahead of pace";
        QTest::newRow("negative-minute-boundary") << "Codex" << "weekly" << qint64(604800) << qint64(-60) << "1m behind pace";
        QTest::newRow("minute") << "Claude" << "session" << qint64(18000) << qint64(61) << "1m ahead of pace";
        QTest::newRow("round-hour") << "Claude" << "session" << qint64(18000) << qint64(3590) << "1h ahead of pace";
        QTest::newRow("round-day") << "Codex" << "weekly" << qint64(604800) << qint64(86390) << "1d ahead of pace";
    }
    void pacingTimeOffsets() {
        QFETCH(QString, provider); QFETCH(QString, id); QFETCH(qint64, duration);
        QFETCH(qint64, offsetSeconds); QFETCH(QString, label);
        const auto now = QDateTime::fromString("2026-09-07T12:00:00Z", Qt::ISODate);
        const QVariantMap bucket{{"id", id}, {"utilization", 50.0 + 100.0 * offsetSeconds / duration},
            {"resets_at", now.addSecs(duration / 2).toString(Qt::ISODate)}};
        const auto pace = Usage::pacing(provider, bucket, now);
        QCOMPARE(pace["label"].toString(), label);
        QCOMPARE(pace["onPace"].toBool(), std::abs(offsetSeconds) < 60);
        QCOMPARE(pace["over"].toBool(), offsetSeconds >= 60);
        QVERIFY(pace["detail"].toString().contains("pp"));
        QVERIFY(pace["detail"].toString().contains("does not predict"));
        if (offsetSeconds >= 60) QVERIFY(pace["detail"].toString().contains("scheduled for"));
        if (offsetSeconds <= -60) QVERIFY(pace["detail"].toString().contains("in reserve"));
        // The detail's pace phrase must agree with the label, so the neutral
        // band never reads "over pace" beneath an "On pace" label.
        const QString detail = pace["detail"].toString();
        if (std::abs(offsetSeconds) < 60) {
            QVERIFY(detail.contains("pp from pace"));
            QVERIFY(!detail.contains("over pace") && !detail.contains("under pace"));
        } else if (offsetSeconds > 0) QVERIFY(detail.contains("pp over pace"));
        else QVERIFY(detail.contains("pp under pace"));
    }
    void pacingUnknownAndExpiredWindows() {
        const auto now = QDateTime::fromString("2026-09-07T12:00:00Z", Qt::ISODate);
        QVariantMap bucket{{"id", "session"}, {"utilization", 25}};
        QVERIFY(!Usage::pacing("Claude", bucket, now)["available"].toBool());
        for (int seconds : {-1, 0, 5 * 3600 + 1}) {
            bucket["resets_at"] = now.addSecs(seconds).toString(Qt::ISODate);
            QVERIFY(!Usage::pacing("Claude", bucket, now)["available"].toBool());
        }
        bucket["resets_at"] = now.addSecs(5 * 3600).toString(Qt::ISODate);
        QCOMPARE(Usage::pacing("Claude", bucket, now)["expected"].toDouble(), 0.0);
        QCOMPARE(Usage::pacing("Claude", bucket, now.addSecs(3600))["expected"].toDouble(), 20.0);
        QVERIFY(!Usage::pacing("Unknown", bucket, now)["available"].toBool());
        bucket["id"] = "extra";
        QVERIFY(!Usage::pacing("Claude", bucket, now)["available"].toBool());
        bucket["id"] = "on_demand"; bucket["utilization"] = 0; bucket["status_text"] = "Enabled";
        QVERIFY(!Usage::pacing("Cursor", bucket, now)["available"].toBool());
        bucket["status_text"] = "$0 / $100";
        QVERIFY(Usage::pacing("Cursor", bucket, now)["available"].toBool());
    }
    void pacingCalendarMonths() {
        for (int year : {2024, 2025}) {
            const auto reset = QDateTime(QDate(year, 3, 1), QTime(0, 0), QTimeZone::UTC);
            const auto start = reset.addMonths(-1);
            const auto halfway = start.addSecs(start.secsTo(reset) / 2);
            const QVariantMap bucket{{"id", "credits"}, {"utilization", 35}, {"resets_at", reset.toString(Qt::ISODate)}};
            QCOMPARE(Usage::pacing("Grok", bucket, halfway)["expected"].toDouble(), 50.0);
            auto onDemand = bucket; onDemand["id"] = "on_demand"; onDemand["status_text"] = "$35 / $100 this cycle";
            QCOMPARE(Usage::pacing("Grok", onDemand, halfway)["expected"].toDouble(), 50.0);
            QCOMPARE(Usage::notches("Grok", onDemand).size(), (start.daysTo(reset) - 1) / 7);
            onDemand["utilization"] = 0; onDemand["status_text"] = "On-demand enabled";
            QVERIFY(!Usage::pacing("Grok", onDemand, halfway)["available"].toBool());
        }
    }
    void periodNotches() {
        QVariantMap bucket{{"id", "session"}, {"label", "5-Hour"}};
        auto verify = [](const QVariantList &ticks, int count, double step) {
            QCOMPARE(ticks.size(), count);
            for (int i = 0; i < count; ++i)
                QVERIFY(std::abs(ticks[i].toMap()["fraction"].toDouble() - step * (i + 1)) < 0.000001);
        };
        // Known periods retain their scale even when the API omits a reset time.
        verify(Usage::notches("Claude", bucket), 4, 1.0 / 5);
        verify(Usage::notches("Codex", bucket), 4, 1.0 / 5);
        QCOMPARE(Usage::notches("Claude", bucket)[0].toMap()["label"].toString(), QString("Hour 1"));
        bucket["id"] = "weekly_grok_bot";
        verify(Usage::notches("Cursor", bucket), 6, 1.0 / 7);
        bucket["id"] = "session"; bucket["label"] = "Weekly";
        verify(Usage::notches("Claude", bucket), 6, 1.0 / 7);
        bucket["id"] = "plan";
        verify(Usage::notches("Cursor", bucket), 4, 7.0 / 30);
        QCOMPARE(Usage::notches("Cursor", bucket)[3].toMap()["label"].toString(), QString("Week 4 · day 28"));
        for (const auto &date : {"2025-03-01", "2024-03-01", "2025-05-01", "2025-02-01"}) {
            const auto reset = QDateTime::fromString(QString(date) + "T00:00:00Z", Qt::ISODate);
            const int days = reset.addMonths(-1).daysTo(reset);
            bucket["resets_at"] = reset.toString(Qt::ISODate);
            verify(Usage::notches("Grok", bucket), (days - 1) / 7, 7.0 / days);
        }
        bucket.remove("resets_at");
        QVERIFY(Usage::notches("Grok", bucket).isEmpty());
        QVERIFY(Usage::notches("Unknown", bucket).isEmpty());
        bucket["id"] = "extra";
        QVERIFY(Usage::notches("Claude", bucket).isEmpty());
    }
    void concernUsesRemainingWindow() {
        const auto now = QDateTime::fromString("2026-09-08T12:00:00Z", Qt::ISODate);
        auto assess = [&](double used, double elapsed) {
            const QVariantMap bucket{{"id", "session"}, {"utilization", used},
                {"resets_at", now.addSecs(qRound64((100.0 - elapsed) * 180)).toString(Qt::ISODate)}};
            return Usage::concern("Claude", bucket, now);
        };
        struct Case { double used; double elapsed; int severity; };
        const QList<Case> cases {
            {2, 0, 0}, {12, 10, 0}, // Small early bursts are harmless.
            {82, 80, 1}, {92, 90, 1}, {95, 90, 3}, // Same small lead matters later.
            {54.9, 50, 0}, {55, 50, 1}, {62.4, 50, 1}, {62.5, 50, 2},
            {74.9, 50, 2}, {75, 50, 3}, // Remaining-budget boundary values.
            {90, 90, 0}, {94, 96, 0}, // High usage alone is not alarming on pace.
            {95, 96, 1}, {99, 99.5, 2}, {100, 99.9, 3}, // Low-capacity safety floor.
            {50, 80, 0}, {0, 99.9, 0}, {99.95, 99.9, 3}
        };
        for (const auto &c : cases) {
            const auto result = assess(c.used, c.elapsed);
            QVERIFY(result["available"].toBool());
            QCOMPARE(result["severity"].toInt(), c.severity);
            QVERIFY(std::isfinite(result["pressure"].toDouble()));
        }
        QVERIFY(assess(12, 10)["pressure"].toDouble() < 0.03);
        QCOMPARE(assess(95, 90)["pressure"].toDouble(), 0.5);
        // Spending more cannot reduce concern; time passing without spending can.
        for (double elapsed : {0.0, 25.0, 50.0, 90.0, 99.0}) {
            int previous = 0;
            for (int used = 0; used <= 100; ++used) {
                const int severity = assess(used, elapsed)["severity"].toInt();
                QVERIFY(severity >= previous); previous = severity;
            }
        }
        QCOMPARE(assess(60, 20)["severity"].toInt(), 3);
        QCOMPARE(assess(60, 50)["severity"].toInt(), 1);
        QCOMPARE(assess(60, 70)["severity"].toInt(), 0);
    }
    void concernWithoutTiming() {
        const auto now = QDateTime::fromString("2026-09-08T12:00:00Z", Qt::ISODate);
        QVariantMap bucket{{"id", "session"}, {"utilization", 90}};
        auto result = Usage::concern("Codex", bucket, now);
        QVERIFY(!result["available"].toBool()); QCOMPARE(result["severity"].toInt(), 3);
        QVERIFY(result["detail"].toString().contains("timing is unavailable"));
        bucket["utilization"] = 75; QCOMPARE(Usage::concern("Codex", bucket, now)["severity"].toInt(), 2);
        bucket["utilization"] = 50; QCOMPARE(Usage::concern("Codex", bucket, now)["severity"].toInt(), 1);
        bucket["utilization"] = 2; QCOMPARE(Usage::concern("Codex", bucket, now)["severity"].toInt(), 0);
        bucket["utilization"] = 90; bucket["resets_at"] = now.toString(Qt::ISODate);
        result = Usage::concern("Codex", bucket, now);
        QVERIFY(!result["available"].toBool()); QCOMPARE(result["severity"].toInt(), 3);
        bucket["id"] = "on_demand"; bucket["utilization"] = 0; bucket["status_text"] = "Enabled";
        QCOMPARE(Usage::concern("Cursor", bucket, now)["severity"].toInt(), 0);
    }
    void warningTransitionsAndHysteresis() {
        using Level = Usage::WarningLevel;
        Usage::WarningState state;
        auto step = [&](double pressure, double used = 20, QString window = "window-a") {
            return Usage::advanceWarning(state, used, true, pressure, window);
        };
        auto transition = step(0.02); QCOMPARE(transition.to, Level::Normal); QVERIFY(!transition.notify);
        transition = step(0.10); QCOMPARE(transition.to, Level::Watch); QVERIFY(!transition.notify);
        QCOMPARE(step(0.09).to, Level::Watch); // Avoid jitter around the entry boundary.
        QCOMPARE(step(0.079).to, Level::Normal);
        transition = step(0.25); QCOMPARE(transition.to, Level::Warning); QVERIFY(transition.notify);
        QVERIFY(!step(0.26).notify); QCOMPARE(step(0.21).to, Level::Warning);
        transition = step(0.19); QCOMPARE(transition.to, Level::Watch); QVERIFY(!transition.notify);
        QVERIFY(step(0.25).notify); // A genuine recovery re-arms this alert tier.
        transition = step(0.50); QCOMPARE(transition.to, Level::Critical); QVERIFY(transition.notify);
        QCOMPARE(step(0.45).to, Level::Critical); QVERIFY(!step(0.50).notify);
        transition = step(0.39); QCOMPARE(transition.to, Level::Warning); QVERIFY(!transition.notify);
        transition = step(0.50, 20, "window-b"); QVERIFY(transition.reset); QVERIFY(!transition.notify);
        QCOMPARE(step(0.0, 0, "window-c").to, Level::Normal);
        Usage::WarningState independent;
        auto first = Usage::advanceWarning(independent, 80, true, 0.6, "window-a");
        QCOMPARE(first.to, Level::Critical); QVERIFY(!first.notify); // Startup baseline, not an alert storm.
        QCOMPARE(state.level, Level::Normal);
        QCOMPARE(step(0, 100).to, Level::Critical);
        QCOMPARE(step(0, 99.7).to, Level::Critical);
        QCOMPARE(step(0, 99.4).to, Level::Warning);
        QCOMPARE(step(0, 97).to, Level::Watch);
        QCOMPARE(step(0, 93).to, Level::Normal);
        Usage::WarningState untimed;
        Usage::advanceWarning(untimed, 0, false, 0, "");
        QVERIFY(Usage::advanceWarning(untimed, 90, false, 0, "").notify);
        QCOMPARE(Usage::advanceWarning(untimed, 87, false, 0, "").to, Level::Critical);
        QCOMPARE(Usage::advanceWarning(untimed, 84, false, 0, "").to, Level::Warning);
    }
    void controllerOwnsStatesAndAlerts() {
        QTemporaryDir dir;
        QTcpServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        const auto now = QDateTime::currentDateTimeUtc();
        QString reset = now.addSecs(9000).toString(Qt::ISODate);
        double used = 50; int httpStatus = 200;
        auto payload = [&] {
            auto provider = QJsonDocument::fromJson(TestUsage::snapshot()).array()[0].toObject();
            provider["buckets"] = QJsonArray{
                QJsonObject{{"id", "session"}, {"label", "Session"}, {"utilization", used}, {"resets_at", reset}},
                QJsonObject{{"id", "weekly"}, {"label", "Weekly"}, {"utilization", 0}, {"resets_at", now.addDays(7).toString(Qt::ISODate)}}};
            return QJsonDocument(QJsonArray{provider}).toJson();
        };
        connect(&server, &QTcpServer::newConnection, this, [&] {
            auto socket = server.nextPendingConnection();
            connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                const auto request = socket->property("request").toByteArray() + socket->readAll();
                socket->setProperty("request", request);
                if (!request.contains("\r\n\r\n")) return;
                const auto body = payload();
                socket->write("HTTP/1.1 " + QByteArray::number(httpStatus) + " Test\r\nContent-Type: application/json\r\nContent-Length: "
                    + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                socket->disconnectFromHost();
            });
        });
        Controller controller(dir.filePath("settings.json"), nullptr, true, {}, disabledCredentials());
        QSignalSpy alerts(controller.notifications(), &Notifications::desktopNotification);
        const QString url = QString("http://127.0.0.1:%1").arg(server.serverPort());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", url}, {"interval", 60}, {"notifications", true}}).isEmpty());
        QTRY_COMPARE(controller.state()["status"].toString(), "ready");
        auto concern = [&] { return controller.concern("Claude", QVariantMap{{"id", "session"}}); };
        QCOMPARE(concern()["severity"].toInt(), 0); QCOMPARE(alerts.size(), 0);
        struct Step { double used; int severity; int alerts; };
        for (const Step step : {Step{60,1,0}, {68,2,1}, {66,2,1}, {62,2,1}, {59,1,1},
                               {68,2,2}, {80,3,3}, {72,3,3}, {68,2,3}, {50,0,3}}) {
            used = step.used; controller.refresh();
            QTRY_VERIFY(!controller.state()["loading"].toBool());
            QCOMPARE(concern()["severity"].toInt(), step.severity);
            QCOMPARE(alerts.size(), step.alerts);
            QCOMPARE(controller.notifications()->unreadCount(), step.alerts ? 1 : 0);

            QCOMPARE(concern()["color"].toString(), controller.warningColor(step.severity));
            QCOMPARE(controller.concern("Claude", QVariantMap{{"id", "weekly"}})["severity"].toInt(), 0);
        }
        controller.notifications()->present();
        const auto event = controller.notifications()->presented().first().toMap();
        QCOMPARE(event["target"].toString(), "meter_Claude_session");
        QVERIFY(event["title"].toString().contains("Critical"));
        controller.notifications()->endPresentation();
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", url}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_VERIFY(!controller.state()["loading"].toBool());
        used = 80; controller.refresh(); QTRY_VERIFY(!controller.state()["loading"].toBool());
        QCOMPARE(concern()["severity"].toInt(), 3); QCOMPARE(alerts.size(), 3);
        QCOMPARE(controller.notifications()->unreadCount(), 0);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", url}, {"interval", 60}, {"notifications", true}}).isEmpty());
        QTRY_VERIFY(!controller.state()["loading"].toBool()); QCOMPARE(alerts.size(), 3);
        httpStatus = 503; controller.refresh(); QTRY_COMPARE(controller.state()["status"].toString(), "offline");
        QCOMPARE(concern()["severity"].toInt(), 3); QCOMPARE(alerts.size(), 3);
        httpStatus = 200; used = 0; reset = now.addSecs(18000).toString(Qt::ISODate);
        controller.refresh(); QTRY_COMPARE(controller.state()["status"].toString(), "ready");
        QCOMPARE(concern()["severity"].toInt(), 0); QCOMPARE(alerts.size(), 4);
        QVERIFY(alerts.last()[0].toString().contains("Usage reset early"));
        used = 94; reset = QDateTime::currentDateTimeUtc().addSecs(2).toString(Qt::ISODateWithMs);
        controller.refresh(); QTRY_VERIFY(!controller.state()["loading"].toBool());
        QCOMPARE(concern()["severity"].toInt(), 0);
        QTest::qWait(2200); // A cached near-reset reading must not become a new critical alert.
        controller.refresh(); QTRY_VERIFY(!controller.state()["loading"].toBool());
        QCOMPARE(concern()["severity"].toInt(), 0); QCOMPARE(alerts.size(), 4);
        QVERIFY(!concern()["available"].toBool());
        QVERIFY(concern()["detail"].toString().contains("reset time has passed"));
    }
    void connectionLifecycle() {
        QTemporaryDir dir; const QString path = dir.filePath("settings.json");
        QTcpServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        int status = 200; QByteArray body = TestUsage::snapshot(); QByteArray received;
        connect(&server, &QTcpServer::newConnection, this, [&] {
            auto socket = server.nextPendingConnection();
            connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                const QByteArray request = socket->readAll();
                if (!request.isEmpty() && request[0] == char(0x16)) { socket->disconnectFromHost(); return; }
                received += request;
                if (!received.endsWith("\r\n\r\n")) return;
                socket->write("HTTP/1.1 " + QByteArray::number(status) + " Test\r\nContent-Type: application/json\r\nContent-Length: " + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                socket->disconnectFromHost();
            });
        });
        Controller controller(path, nullptr, true, {}, disabledCredentials());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", QString("http://127.0.0.1:%1/base/").arg(server.serverPort())}, {"token", "test-secret"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.state()["status"].toString(), "ready");
        QVERIFY(received.startsWith("GET /base/api/v1/usage "));
        QVERIFY(HttpAssertions::hasHeader(received, "Authorization", "Bearer test-secret"));
        controller.moveProvider("Grok", "Claude", false);
        QCOMPARE(controller.primary(), QString("Grok"));
        QCOMPARE(controller.providers()[1].toMap()["provider_name"].toString(), QString("Claude"));
        controller.moveProvider("Claude", "Cursor", true);
        QCOMPARE(controller.providers()[3].toMap()["provider_name"].toString(), QString("Claude"));
        ControllerFixture orderReload(path);
        QTRY_COMPARE(orderReload.providers().size(), 4);
        QCOMPARE(orderReload.primary(), QString("Grok"));
        QCOMPARE(orderReload.providers()[3].toMap()["provider_name"].toString(), QString("Claude"));
        controller.moveProvider("unknown", "Grok", false);
        QCOMPARE(controller.primary(), QString("Grok"));
        const auto previous = controller.providers();
        // Every backend failure masks raw success in place: same providers and order,
        // no meters or action metadata, and a secret-free error for IPC consumers.
        auto expectMasked = [&] {
            const auto current = controller.providers();
            QCOMPARE(current.size(), previous.size());
            for (int i = 0; i < current.size(); ++i) {
                const auto provider = current[i].toMap();
                QCOMPARE(provider["provider_name"].toString(), previous[i].toMap()["provider_name"].toString());
                QVERIFY(!provider["is_success"].toBool()); QVERIFY(provider["buckets"].toList().isEmpty());
                QVERIFY(provider["rate_limit_reset_credits"].isNull());
                QCOMPARE(provider["error"].toString(), controller.state()["message"].toString());
                QVERIFY(!provider["error"].toString().contains("test-secret"));
            }
        };
        status = 401; body = "{}"; received.clear(); controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), "offline"); expectMasked();
        QVERIFY(!controller.state()["message"].toString().contains("test-secret"));
        QCOMPARE(controller.state()["errorKind"].toString(), QString("auth"));
        QCOMPARE(controller.state()["retryAttempt"].toInt(), 1);
        QVERIFY(controller.state()["retrySeconds"].toInt() > 115);
        QVERIFY(!controller.diagnosticText().contains("test-secret"));
        QVERIFY(!controller.diagnosticText().contains("127.0.0.1"));
        for (int attempt : {2, 3, 4}) {
            controller.refresh(); QTRY_VERIFY(!controller.state()["loading"].toBool());
            QCOMPARE(controller.state()["retryAttempt"].toInt(), attempt);
            const int expected = attempt == 2 ? 240 : 300;
            QVERIFY(controller.state()["retrySeconds"].toInt() <= expected);
            QVERIFY(controller.state()["retrySeconds"].toInt() > expected - 5);
        }
#ifndef Q_OS_WIN
        // POSIX mode bits do not describe the Windows ACL used by QSaveFile.
        QVERIFY(!(QFile::permissions(path) & (QFileDevice::ReadGroup | QFileDevice::ReadOther)));
#endif
        Controller restored(path, nullptr, true, {}, disabledCredentials()); QCOMPARE(restored.settings()["hasToken"].toBool(), true);
        QVERIFY(!restored.settings().contains("token"));
        received.clear(); status = 200; body = "[{}]"; controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), "offline"); QTRY_VERIFY(!controller.state()["loading"].toBool());
        expectMasked();
        QCOMPARE(controller.state()["errorKind"].toString(), QString("malformed"));
        status = 200; body = TestUsage::snapshot(); controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), "ready");
        QCOMPARE(controller.state()["retryAttempt"].toInt(), 0);
        QVERIFY(controller.state()["errorKind"].toString().isEmpty());
        QVERIFY(controller.state()["retrySeconds"].toInt() <= 60);
        QVERIFY(controller.diagnosticText().contains("Snapshot received"));
        controller.clearDiagnostics(); QVERIFY(controller.diagnostics().isEmpty());
        // Reordering is a synchronous event with no response payload or account labels.
        for (int i = 0; i < 502; ++i) controller.moveProvider(i % 2 ? "Claude" : "Grok", i % 2 ? "Grok" : "Claude", false);
        QCOMPARE(controller.diagnostics().size(), 500);
        QVERIFY(!controller.diagnosticText().contains("test-secret"));
    }
    void defaultLocalUsageTransportFailureKeepsBackoff() {
        QTemporaryDir dir; QTcpServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        int healthRequests = 0, usageRequests = 0;
        connect(&server, &QTcpServer::newConnection, this, [&] {
            while (auto socket = server.nextPendingConnection()) {
                connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                    if (socket->property("handled").toBool()) return;
                    const QByteArray request = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", request);
                    if (!request.contains("\r\n\r\n")) return;
                    socket->setProperty("handled", true);
                    if (request.startsWith("GET /api/v1/health ")) {
                        ++healthRequests;
                        const QByteArray body = R"({"status":"ok","version":"fixture","providers":[]})";
                        socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                            + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                    } else if (request.startsWith("GET /api/v1/usage ")) ++usageRequests;
                    socket->disconnectFromHost();
                });
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            }
        });
        ManagedServerOptions options; options.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(server.serverPort()));
        options.executablePath = dir.filePath("must-not-spawn"); options.probeTimeoutMs = 1000;
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, disabledCredentials());
        QVERIFY(controller.providers().isEmpty());
        QCOMPARE(controller.state()["lastGood"].toLongLong(), 0);
        QCOMPARE(controller.settings()["mode"].toString(), QString("local"));
        QCOMPARE(controller.backendUrl(), options.localUrl.toString());
        QTRY_COMPARE(controller.state()["status"].toString(), QString("offline"));
        QVERIFY(usageRequests >= 1 && usageRequests <= 2); // Qt may transparently retry one idempotent GET.
        QTRY_VERIFY(healthRequests >= 2);
        // A usage transport failure is a network failure: the first retry waits
        // five seconds rather than hammering the probe, and never fires at once.
        QVERIFY(controller.state()["retrySeconds"].toInt() > 0);
        QVERIFY(controller.state()["retrySeconds"].toInt() <= 5);
        QVERIFY(controller.providers().isEmpty());
        QCOMPARE(controller.state()["lastGood"].toLongLong(), 0);
        QCOMPARE(controller.diagnosticText().count("Requesting usage snapshot."), 1);
        const int stableHealth = healthRequests, stableUsage = usageRequests;
        QTest::qWait(300);
        QCOMPARE(usageRequests, stableUsage); QCOMPARE(healthRequests, stableHealth);
        QCOMPARE(controller.diagnosticText().count("Requesting usage snapshot."), 1);
        QCOMPARE(controller.state()["status"].toString(), QString("offline"));
    }
    void localRecoveryStaysOfflineUntilSnapshotAccepted() {
        QTemporaryDir dir; QTcpServer server;
        QVERIFY(server.listen(QHostAddress::LocalHost));
        const quint16 port = server.serverPort();
        server.close();

        ManagedServerOptions options;
        options.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(port));
        options.executablePath = dir.filePath("must-not-spawn");
        options.probeTimeoutMs = 1000;
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, disabledCredentials());
        QTRY_COMPARE(controller.state()["status"].toString(), QString("offline"));
        QVERIFY(controller.providers().isEmpty());

        QVERIFY(server.listen(QHostAddress::LocalHost, port));
        connect(&server, &QTcpServer::newConnection, this, [&] {
            while (auto socket = server.nextPendingConnection()) {
                connect(socket, &QTcpSocket::readyRead, socket, [socket] {
                    const QByteArray request = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", request);
                    if (!request.contains("\r\n\r\n") || socket->property("handled").toBool()) return;
                    socket->setProperty("handled", true);
                    const QByteArray body = request.startsWith("GET /api/v1/health ")
                        ? QByteArray(R"({"status":"ok","version":"fixture","providers":[]})")
                        : TestUsage::snapshot();
                    socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                    socket->disconnectFromHost();
                });
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            }
        });

        QStringList observedStates;
        connect(&controller, &Controller::changed, this, [&] {
            observedStates.append(controller.state()["status"].toString());
        });
        controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QString("ready"));
        QCOMPARE(controller.providers().size(), 4);
        QVERIFY(!observedStates.contains(QStringLiteral("connecting")));
        QVERIFY(observedStates.contains(QStringLiteral("offline")));
        QCOMPARE(observedStates.last(), QStringLiteral("ready"));
    }
    void attachedLocalUsageAndVersionNeverDiscloseSavedToken() {
        QTemporaryDir dir; QTcpServer impostor;
        QVERIFY(impostor.listen(QHostAddress::LocalHost));
        QList<QByteArray> received;
        connect(&impostor, &QTcpServer::newConnection, this, [&] {
            while (auto socket = impostor.nextPendingConnection()) {
                connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                    if (socket->property("handled").toBool()) return;
                    const QByteArray request = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", request);
                    if (!request.contains("\r\n\r\n")) return;
                    socket->setProperty("handled", true); received.append(request);
                    const QByteArray body = request.startsWith("GET /api/v1/health ")
                        ? QByteArray(R"({"status":"ok","version":"fixture","providers":[]})")
                        : TestUsage::snapshot();
                    socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                    socket->disconnectFromHost();
                });
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
            }
        });
        const QString path = dir.filePath("settings.json");
        SettingsService settings(path, false);
        auto saved = settings.value(); saved.connectionMode = "local"; saved.token = "private-saved-token";
        QVERIFY(settings.save(saved, true).isEmpty());
        ManagedServerOptions options;
        options.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(impostor.serverPort()));
        options.executablePath = dir.filePath("must-not-spawn");
        Controller controller(path, nullptr, false, options, disabledCredentials());
        QTRY_COMPARE(controller.state()["status"].toString(), QString("ready"));
        AppInfo info;
        info.setBackend(controller.backendUrl(), controller.backendToken()); info.refreshServer();
        QTRY_COMPARE(info.serverVersion(), QString("fixture"));
        QVERIFY(received.size() >= 3); // Initial health, usage, and the version check.
        for (const auto &request : received) {
            QVERIFY(!request.toLower().contains("authorization:"));
            QVERIFY(!request.contains("private-saved-token"));
        }
        SettingsService unchanged(path, false);
        QCOMPARE(unchanged.value().token, QString("private-saved-token"));
    }
    void localModeIgnoresHiddenInvalidRemoteAddress() {
        QTemporaryDir dir; ManagedServerOptions options;
        options.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(65534));
        options.executablePath = dir.filePath("missing-server"); options.probeTimeoutMs = 50;
        const QString path = dir.filePath("settings.json");
        SettingsService service(path, false); auto saved = service.value();
        saved.connectionMode = "remote"; saved.url = "https://example.test/base";
        QVERIFY(service.save(saved, true).isEmpty());
        Controller controller(path, nullptr, false, options, disabledCredentials());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "local"}, {"url", "not a valid hidden URL"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QCOMPARE(controller.settings()["mode"].toString(), QString("local"));
        QCOMPARE(controller.settings()["url"].toString(), QString("https://example.test/base"));
        QCOMPARE(controller.backendUrl(), options.localUrl.toString());
    }
    void terminalLocalFailureCancelsStaleUsage() {
        QTemporaryDir dir; const auto record = dir.filePath("record");
        QTcpServer reservation; QVERIFY(reservation.listen(QHostAddress::LocalHost));
        const quint16 port = reservation.serverPort(); reservation.close();
        qputenv("HEADROOM_FIXTURE_MODE", "ready-crash"); qputenv("HEADROOM_FIXTURE_RECORD", record.toUtf8());
        ManagedServerOptions options;
        options.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(port));
        options.executablePath = QStringLiteral(MANAGED_FIXTURE_PATH);
        options.probeTimeoutMs = 8000; options.readinessProbeTimeoutMs = 750;
        options.readinessIntervalMs = 50; options.readinessAttempts = 30; options.restartLimit = 2;
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, disabledCredentials());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "local"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE_WITH_TIMEOUT(controller.state()["errorKind"].toString(), QString("restart"), 30000);
        QCOMPARE(controller.state()["status"].toString(), QString("offline"));
        QVERIFY(!controller.state()["loading"].toBool());
        QCOMPARE(controller.state()["retrySeconds"].toInt(), 0);
        QFile file(record); QVERIFY(file.open(QIODevice::ReadOnly)); QCOMPARE(file.readAll().count("start\n"), 3);
        QTest::qWait(300);
        QCOMPARE(controller.state()["status"].toString(), QString("offline"));
        QVERIFY(!controller.state()["loading"].toBool());
        file.seek(0); QCOMPARE(file.readAll().count("start\n"), 3);
        qunsetenv("HEADROOM_FIXTURE_MODE"); qunsetenv("HEADROOM_FIXTURE_RECORD");
    }
    void controllerRefusesUsageRedirectWithBearer() {
        QTemporaryDir dir; QTcpServer origin, destination;
        QVERIFY(origin.listen(QHostAddress::LocalHost)); QVERIFY(destination.listen(QHostAddress::LocalHost));
        int destinationRequests = 0;
        connect(&destination, &QTcpServer::newConnection, this, [&] {
            while (auto socket = destination.nextPendingConnection()) {
                ++destinationRequests; socket->disconnectFromHost(); socket->deleteLater();
            }
        });
        connect(&origin, &QTcpServer::newConnection, this, [&] {
            while (auto socket = origin.nextPendingConnection()) {
                connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                    const auto request = socket->readAll();
                    if (!request.isEmpty() && request[0] == char(0x16)) { socket->disconnectFromHost(); return; }
                    if (!request.contains("\r\n\r\n")) return;
                    const QByteArray location = "http://127.0.0.1:" + QByteArray::number(destination.serverPort()) + "/target";
                    socket->write("HTTP/1.1 302 Found\r\nLocation: " + location + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
                    socket->disconnectFromHost();
                });
            }
        });
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, disabledCredentials());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", QString("http://127.0.0.1:%1").arg(origin.serverPort())}, {"token", "synthetic-bearer"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.state()["status"].toString(), QString("offline"));
        QVERIFY(controller.state()["message"].toString().contains("redirected"));
        QCOMPARE(destinationRequests, 0);
    }
    void controllerRefusesSameOriginUsageRedirect() {
        QTemporaryDir dir; QTcpServer origin; QVERIFY(origin.listen(QHostAddress::LocalHost));
        int redirectedRequests = 0;
        connect(&origin, &QTcpServer::newConnection, this, [&] {
            while (auto socket = origin.nextPendingConnection()) connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                const auto request = socket->property("request").toByteArray() + socket->readAll();
                if (!request.isEmpty() && request[0] == char(0x16)) { socket->disconnectFromHost(); return; }
                socket->setProperty("request", request); if (!request.contains("\r\n\r\n")) return;
                if (request.startsWith("GET /target ")) { ++redirectedRequests; socket->write("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n[]"); }
                else socket->write("HTTP/1.1 302 Found\r\nLocation: /target\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
                socket->disconnectFromHost();
            });
        });
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, disabledCredentials());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", QString("http://127.0.0.1:%1").arg(origin.serverPort())}, {"token", "synthetic-bearer"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.state()["status"].toString(), QString("offline"));
        QVERIFY(controller.state()["message"].toString().contains("redirected")); QCOMPARE(redirectedRequests, 0);
    }
    void endpointAndTokenSwitchRejectsLateOldUsage() {
        QTemporaryDir dir; QTcpServer oldServer, newServer;
        QVERIFY(oldServer.listen(QHostAddress::LocalHost)); QVERIFY(newServer.listen(QHostAddress::LocalHost));
        QPointer<QTcpSocket> held; QByteArray oldRequest, newRequest;
        connect(&oldServer, &QTcpServer::newConnection, this, [&] {
            held = oldServer.nextPendingConnection();
            auto socket = held.data();
            connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                const auto bytes = socket->readAll();
                if (!bytes.isEmpty() && bytes[0] == char(0x16)) { socket->disconnectFromHost(); return; }
                oldRequest += bytes;
            });
        });
        auto fresh = QJsonDocument::fromJson(TestUsage::snapshot()).array().at(1).toObject();
        fresh["provider_name"] = "Codex";
        const QByteArray freshBody = QJsonDocument(QJsonArray{fresh}).toJson(QJsonDocument::Compact);
        connect(&newServer, &QTcpServer::newConnection, this, [&] {
            auto socket = newServer.nextPendingConnection();
            connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                const auto bytes = socket->readAll();
                if (!bytes.isEmpty() && bytes[0] == char(0x16)) { socket->disconnectFromHost(); return; }
                newRequest += bytes; if (!newRequest.contains("\r\n\r\n")) return;
                socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: " +
                    QByteArray::number(freshBody.size()) + "\r\nConnection: close\r\n\r\n" + freshBody);
                socket->disconnectFromHost();
            });
        });
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, disabledCredentials());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", QString("http://127.0.0.1:%1").arg(oldServer.serverPort())}, {"token", "old-token"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_VERIFY(held && oldRequest.contains("\r\n\r\n"));
        QVERIFY(HttpAssertions::hasHeader(oldRequest, "Authorization", "Bearer old-token"));
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", QString("http://127.0.0.1:%1").arg(newServer.serverPort())}, {"token", "new-token"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.state()["status"].toString(), QString("ready"));
        QVERIFY(HttpAssertions::hasHeader(newRequest, "Authorization", "Bearer new-token"));
        QCOMPARE(controller.providers().first().toMap()["provider_name"].toString(), QString("Codex"));
        if (held) {
            const auto stale = TestUsage::snapshot();
            held->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: " +
                QByteArray::number(stale.size()) + "\r\nConnection: close\r\n\r\n" + stale);
            held->disconnectFromHost();
        }
        QTest::qWait(100);
        QCOMPARE(controller.providers().first().toMap()["provider_name"].toString(), QString("Codex"));
    }
    void controllerReplacesOnlyRecoveredProvider() {
        QTemporaryDir dir; const auto record = dir.filePath("server-record");
        QTcpServer reservation; QVERIFY(reservation.listen(QHostAddress::LocalHost));
        const quint16 port = reservation.serverPort(); reservation.close();
        qputenv("HEADROOM_FIXTURE_MODE", "controller-recovery");
        qputenv("HEADROOM_FIXTURE_RECORD", record.toUtf8());
        qputenv("HEADROOM_CREDENTIAL_FIXTURE_MODE", "valid");
        CredentialServiceOptions credentials; credentials.enabled = true;
        credentials.helperPath = QStringLiteral(CREDENTIAL_FIXTURE_PATH); credentials.retryCooldownMs = 1000;
        ManagedServerOptions options;
        options.localUrl = QUrl(QString("http://127.0.0.1:%1/").arg(port));
        options.executablePath = QStringLiteral(MANAGED_FIXTURE_PATH);
        options.probeTimeoutMs = 8000; options.readinessProbeTimeoutMs = 750;
        options.readinessIntervalMs = 50; options.readinessAttempts = 30;
        Controller controller(dir.filePath("settings.json"), nullptr, false, options, credentials);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "local"}, {"token", "saved-token-must-not-be-used"}, {"interval", 60}, {"notifications", false}}).isEmpty());
        const auto providerNamed = [&](const QString &name) {
            for (const auto &provider : controller.providers())
                if (provider.toMap()["provider_name"].toString() == name) return provider.toMap();
            return QVariantMap{};
        };
        QTRY_COMPARE_WITH_TIMEOUT(controller.providers().size(), 2, 15000);
        QTRY_VERIFY_WITH_TIMEOUT(providerNamed("Cursor")["is_success"].toBool(), 15000);
        QCOMPARE(providerNamed("Claude")["buckets"].toList().first().toMap()["utilization"].toDouble(), 12.0);
        QCOMPARE(providerNamed("Cursor")["buckets"].toList().first().toMap()["utilization"].toDouble(), 22.0);
        QFile file(record); QVERIFY(file.open(QIODevice::ReadOnly)); const QByteArray requests = file.readAll();
        QCOMPARE(requests.count("GET /api/v1/usage "), 1);
        QCOMPARE(requests.count("PUT /api/v1/providers/cursor/credentials "), 1);
        QVERIFY(!requests.contains("saved-token-must-not-be-used"));
        QVERIFY(!controller.diagnosticText().contains("synthetic-cursor"));
    }
    void controllerUsesSshAndPreservesHttpCredentials()
    {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString path = dir.filePath(QStringLiteral("settings.json"));
        SettingsService settings(path, false);
        auto saved = settings.value(); saved.connectionMode = QStringLiteral("ssh");
        saved.sshUrl = QStringLiteral("ssh://valid"); saved.url = QStringLiteral("https://http.example.test");
        saved.token = QStringLiteral("saved-http-token");
        QVERIFY(settings.save(saved, true).isEmpty());
        CredentialServiceOptions credentials; credentials.enabled = false;
        Controller controller(path, nullptr, false, {}, credentials,
                              SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000});
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QCOMPARE(controller.backendUrl(), QStringLiteral("ssh://valid"));
        QVERIFY(controller.backendToken().isEmpty());
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", QStringLiteral("ssh")}, {"url", QStringLiteral("https://unsaved.example.test")}, {"token", QStringLiteral("unsaved-hidden-token")}, {"interval", 60}, {"notifications", false}, {"forgetToken", true}, {"sshUrl", QStringLiteral("ssh://valid")}}).isEmpty());
        QCOMPARE(controller.settings()["url"].toString(), saved.url);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", QStringLiteral("remote")}, {"url", QStringLiteral("https://http.example.test")}, {"interval", 60}, {"notifications", false}}).isEmpty());
        QCOMPARE(controller.backendToken(), QStringLiteral("saved-http-token"));
    }
    void freshSshConnectionDoesNotRequireHttpAddress()
    {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString path = dir.filePath(QStringLiteral("settings.json"));
        SettingsService settings(path, false);
        auto saved = settings.value(); saved.connectionMode = QStringLiteral("ssh");
        saved.sshUrl = QStringLiteral("ssh://valid"); saved.url.clear(); saved.token.clear();
        QVERIFY(settings.save(saved, true).isEmpty());
        CredentialServiceOptions credentials; credentials.enabled = false;
        Controller controller(path, nullptr, false, {}, credentials,
                              SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000});
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
    }
    void accountPresenceParsesAndDefaultsToPresent() {
        auto data = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        auto absent = data[0].toObject(); absent["account_presence"] = "absent"; data[0] = absent;
        auto present = data[1].toObject(); present["account_presence"] = "present"; data[1] = present;
        auto wrongType = data[2].toObject(); wrongType["account_presence"] = 7; data[2] = wrongType;
        // The fourth row omits the additive field like an older server.
        QVariantList providers;
        QVERIFY(Usage::parse(QJsonDocument(data).toJson(), providers));
        QCOMPARE(providers.size(), 4);
        const auto row = [&](const QString &name) {
            for (const auto &value : providers)
                if (value.toMap()["provider_name"].toString() == name) return value.toMap();
            return QVariantMap{};
        };
        QVERIFY(Usage::isAbsent(row("Claude")));
        QCOMPARE(row("Claude")["account_presence"].toString(), QString("absent"));
        QVERIFY(!Usage::isAbsent(row("Codex")));
        QCOMPARE(row("Codex")["account_presence"].toString(), QString("present"));
        // A non-string value cannot reject the snapshot and stays visible.
        QVERIFY(!Usage::isAbsent(row("Cursor")));
        QCOMPARE(row("Cursor")["account_presence"].toString(), QString("present"));
        QVERIFY(!Usage::isAbsent(row("Grok")));
        QCOMPARE(row("Grok")["account_presence"].toString(), QString("present"));
        QVERIFY(!Usage::isAbsent(QVariantMap{}));
        QVERIFY(!Usage::isAbsent(QVariantMap{{"account_presence", QVariant()}}));
        QVERIFY(!Usage::isAbsent(QVariantMap{{"account_presence", true}}));
        QVERIFY(Usage::isAbsent(QVariantMap{{"account_presence", QString("absent")}}));
    }
    void preferenceOnlySaveWhileReadyDoesNotReconnectAndSshPartialPatchWorks() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QTcpServer server; QVERIFY(server.listen(QHostAddress::LocalHost));
        int usageReads = 0;
        connect(&server, &QTcpServer::newConnection, this, [&] {
            while (auto socket = server.nextPendingConnection()) {
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
                connect(socket, &QTcpSocket::readyRead, socket, [&, socket] {
                    const QByteArray request = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", request);
                    if (!request.contains("\r\n\r\n") || socket->property("handled").toBool()) return;
                    socket->setProperty("handled", true);
                    if (request.startsWith("GET /api/v1/usage ")) ++usageReads;
                    const QByteArray body = request.startsWith("GET /api/v1/providers ")
                        ? QByteArrayLiteral(R"({"providers":[]})") : TestUsage::snapshot();
                    socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                    socket->disconnectFromHost();
                });
            }
        });
        const QString url = QStringLiteral("http://127.0.0.1:%1").arg(server.serverPort());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, disabledCredentials(),
                              SshOptions{QStringLiteral(SSH_FIXTURE_PATH), 1000}, false);
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", url}, {"interval", 60}, {"notifications", true}}).isEmpty());
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QCOMPARE(usageReads, 1);

        QSignalSpy providersSpy(&controller, &Controller::providersChanged);
        QSignalSpy settingsSpy(&controller, &Controller::settingsChanged);
        QSignalSpy changedSpy(&controller, &Controller::changed);
        QVERIFY(controller.saveSettings({{"interval", 120}, {"notifications", false}, {"trayProvider", "constrained"}}).isEmpty());
        QCOMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QCOMPARE(providersSpy.size(), 0);
        QCOMPARE(settingsSpy.size(), 1);
        QCOMPARE(changedSpy.size(), 1);
        QTest::qWait(120);
        QCOMPARE(usageReads, 1);
        QCOMPARE(controller.settings()["interval"].toInt(), 120);
        QVERIFY(!controller.settings()["notifications"].toBool());
        QCOMPARE(controller.settings()["trayProvider"].toString(), QStringLiteral("constrained"));

        // Partial patches while in SSH mode keep the saved SSH address instead of failing validation.
        QVERIFY(controller.saveSettings({{"mode", "ssh"}, {"sshUrl", "ssh://valid"}}).isEmpty());
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QVERIFY2(controller.saveSettings({{"interval", 90}}).isEmpty(), "partial patch in SSH mode must preserve sshUrl");
        QCOMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QCOMPARE(controller.settings()["mode"].toString(), QStringLiteral("ssh"));
        QCOMPARE(controller.settings()["sshUrl"].toString(), QStringLiteral("ssh://valid"));
        QCOMPARE(controller.settings()["interval"].toInt(), 90);
    }
    void credentialRecoveryRestoresHiddenCard() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QSslServer server; TlsFixture::configure(server);
        QVERIFY(server.listen(QHostAddress::LocalHost));
        QByteArray snapshot = R"([{"provider_name":"Cursor","error":"Sign in","is_success":false,"needs_reauth":true,"buckets":[],"auth":{"state":"signed_out","source":null,"sign_in_command":null,"sign_in_url":"https://cursor.com/login","accepts_browser_credentials":true,"checked":[]}}])";
        const QByteArray recovered = R"({"provider":"Cursor","refetched":true,"usage":{"provider_name":"Cursor","error":null,"is_success":true,"needs_reauth":false,"buckets":[{"id":"weekly","label":"Weekly","utilization":12,"resets_at":null,"status_text":null}],"auth":{"state":"signed_in","source":{"kind":"desktop","name":"Firefox"},"sign_in_command":null,"sign_in_url":null,"accepts_browser_credentials":true,"checked":[]}}})";
        bool holdCredentialPut = true;
        QPointer<QTcpSocket> heldPut;
        const auto sendPutResponse = [&](QTcpSocket *socket) {
            if (!socket) return;
            socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                + QByteArray::number(recovered.size()) + "\r\nConnection: close\r\n\r\n" + recovered);
            socket->disconnectFromHost();
        };
        connect(&server, &QTcpServer::pendingConnectionAvailable, this, [&] {
            while (auto socket = server.nextPendingConnection()) {
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
                const auto read = [&, socket] {
                    const QByteArray request = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", request);
                    const auto end = request.indexOf("\r\n\r\n");
                    if (end < 0 || socket->property("handled").toBool()) return;
                    qsizetype contentLength = 0;
                    for (const auto &line : request.first(end).split('\n'))
                        if (line.toLower().startsWith("content-length:")) contentLength = line.sliced(15).trimmed().toLongLong();
                    if (request.size() < end + 4 + contentLength) return;
                    socket->setProperty("handled", true);
                    if (request.startsWith("PUT /api/v1/providers/cursor/credentials ")) {
                        if (holdCredentialPut) { heldPut = socket; return; }
                        sendPutResponse(socket);
                        return;
                    }
                    const QByteArray body = request.startsWith("GET /api/v1/providers ")
                        ? QByteArrayLiteral(R"({"providers":[]})") : snapshot;
                    socket->write("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
                    socket->disconnectFromHost();
                };
                connect(socket, &QTcpSocket::readyRead, socket, read);
                read();
            }
        });
        const QString settingsPath = dir.filePath("settings.json");
        SettingsService init(settingsPath, false);
        auto saved = init.value();
        saved.connectionMode = "remote";
        saved.url = QStringLiteral("https://127.0.0.1:%1").arg(server.serverPort());
        saved.notifications = false;
        QVERIFY(init.save(saved, true).isEmpty());
        saved.remoteCertificate = QString::fromUtf8(TlsFixture::certificate().toPem());
        QVERIFY(init.save(saved, true).isEmpty());

        qputenv("HEADROOM_CREDENTIAL_FIXTURE_MODE", "valid");
        CredentialServiceOptions creds;
        creds.enabled = true;
        creds.helperPath = QStringLiteral(CREDENTIAL_FIXTURE_PATH);
        creds.retryCooldownMs = 10;
        Controller controller(settingsPath, nullptr, false, {}, creds, {}, false);
        controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QTRY_VERIFY(heldPut);
        QVERIFY(controller.hideProvider("Cursor"));
        QVERIFY(controller.visibleProviders().isEmpty());
        QCOMPARE(SettingsService(settingsPath, false).value().hiddenProviders, QStringList{"Cursor"});

        QSignalSpy settingsSpy(&controller, &Controller::settingsChanged);
        holdCredentialPut = false;
        sendPutResponse(heldPut);
        QTRY_COMPARE(controller.visibleProviders().size(), 1);
        QCOMPARE(controller.visibleProviders().first().toMap()["provider_name"].toString(), QStringLiteral("Cursor"));
        QVERIFY(SettingsService(settingsPath, false).value().hiddenProviders.isEmpty());
        QVERIFY(settingsSpy.size() >= 1);
    }
};
QTEST_GUILESS_MAIN(UsageTest)
#include "test_usage.moc"
