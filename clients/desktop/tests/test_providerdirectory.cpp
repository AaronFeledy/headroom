#include "providerdirectory.h"
#include "providerfixture.h"
#include "settings.h"
#include <QTest>

class ProviderDirectoryTest final : public QObject {
    Q_OBJECT
private slots:
    void mergesCatalogAndUsageInServerOrder() {
        auto reply = TestProviders::directory();
        const auto catalog = ProviderDirectory::parse(reply);
        QVERIFY(catalog);
        const QVariantList rows{
            QVariantMap{{"provider_name", "Claude (Work)"}, {"provider_type", "Claude"}, {"account", QVariantMap{{"id", "work"}}}},
            QVariantMap{{"provider_name", "Cursor"}, {"account_presence", "absent"}, {"auth", QVariantMap{{"state", "signed_out"}}}},
            QVariantMap{{"provider_name", "Codex"}, {"account_presence", "present"}, {"auth", QVariantMap{{"state", "signed_out"}}}},
            QVariantMap{{"provider_name", "Claude"}, {"auth", QVariantMap{{"state", "signed_in"}}}},
            QVariantMap{{"provider_name", "Claude (Other)"}, {"provider_type", "Claude"}, {"account", QVariantMap{{"id", "other"}}}},
        };
        DesktopSettings settings;
        settings.hiddenProviders = {"Codex"};
        const ProviderDirectory::Readings readings{rows, settings, [](const auto &) { return QVariantMap{}; }};
        const auto entries = ProviderDirectory::merge(*catalog, readings);
        QStringList providers, statuses;
        for (const auto &value : entries) {
            const auto entry = value.toMap();
            providers.append(entry["provider_name"].toString());
            statuses.append(entry["status"].toString());
        }
        QCOMPARE(providers, (QStringList{"Claude", "Codex", "Cursor", "Grok", "OpenCodeGo", "MuseCode",
            "Antigravity", "Muse", "Claude (Work)", "Claude (Other)"}));
        QCOMPARE(statuses, (QStringList{"connected", "needs_sign_in", "not_found", "waiting", "waiting", "waiting",
            "off", "off", "connected", "connected"}));
        QVERIFY(entries[1].toMap()["hidden"].toBool());
        QVERIFY(!entries[2].toMap()["can_hide"].toBool());
        QVERIFY(!entries[8].toMap()["can_toggle"].toBool());

        const auto legacy = ProviderDirectory::merge({}, readings);
        QCOMPARE(legacy.size(), 5);
        QCOMPARE(legacy.first().toMap()["status"].toString(), QStringLiteral("connected"));
        QCOMPARE(legacy[1].toMap()["status"].toString(), QStringLiteral("needs_sign_in"));
        QCOMPARE(legacy[2].toMap()["status"].toString(), QStringLiteral("not_found"));
        QVERIFY(legacy[1].toMap()["id"].toString().isEmpty());
        QVERIFY(!legacy[1].toMap()["can_toggle"].toBool());
        QCOMPARE(legacy[3].toMap()["row_key"].toString(), QStringLiteral("Claude:work"));
    }

    void refusesMissingTermsAndStripsUnsafeLinks() {
        auto catalog = TestProviders::directory();
        auto entries = catalog["providers"].toArray();
        auto muse = entries.last().toObject();
        muse["terms"] = QJsonValue::Null;
        entries[7] = muse;
        catalog["providers"] = entries;
        QVERIFY(!ProviderDirectory::parse(catalog));

        auto terms = TestProviders::terms();
        auto links = terms["links"].toArray();
        links.append(QJsonObject{{"label", "Insecure"}, {"url", "http://example.test/terms"}});
        links.append(QJsonObject{{"label", "Credentials"}, {"url", "https://user@example.test/terms"}});
        terms["links"] = links;
        const auto safe = ProviderDirectory::parseTerms(terms)["links"].toList();
        QCOMPARE(safe.size(), 1);
        QCOMPARE(safe.first().toMap()["url"].toString(), QStringLiteral("https://example.test/terms"));
    }

    void otherProvidersNeedNoNoticeButASentOneMustBeReadable_data() {
        QTest::addColumn<QJsonValue>("terms"); QTest::addColumn<bool>("listed");
        QTest::newRow("no-notice") << QJsonValue() << true;
        QTest::newRow("notice") << QJsonValue(TestProviders::terms()) << true;
        QTest::newRow("notice-without-text") << QJsonValue(QJsonObject{{"id", "notice-one"}}) << false;
    }
    void otherProvidersNeedNoNoticeButASentOneMustBeReadable() {
        QFETCH(QJsonValue, terms); QFETCH(bool, listed);
        const auto entry = ProviderDirectory::parseEntry(QJsonObject{{"id", "antigravity"}, {"name", "Antigravity"},
            {"enabled", false}, {"locked_by", QJsonValue::Null}, {"terms", terms}});
        QCOMPARE(entry.has_value(), listed);
        if (listed) QCOMPARE(entry->terms.value("id").toString(), terms.toObject().value("id").toString());
    }
};

QTEST_GUILESS_MAIN(ProviderDirectoryTest)
#include "test_providerdirectory.moc"
