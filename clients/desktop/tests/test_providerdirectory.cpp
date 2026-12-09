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

    void cliFieldIsSanitised_data() {
        QTest::addColumn<QJsonValue>("cli"); QTest::addColumn<QVariantMap>("expected");
        const QJsonObject reported{{"command", "agy"}, {"state", "missing"}, {"version", QJsonValue::Null},
            {"installable", true}, {"platform", "linux_amd64"},
            {"install_dir", "/home/u/.local/share/headroom/tools/antigravity/linux_amd64"},
            {"install_command", "headroom providers install antigravity"}};
        const QVariantMap kept{{"command", "agy"}, {"state", "missing"}, {"version", QString()}, {"installable", true},
            {"platform", "linux_amd64"}, {"install_dir", "/home/u/.local/share/headroom/tools/antigravity/linux_amd64"},
            {"has_install_command", true}};
        const auto with = [](QJsonObject object, const QString &key, const QJsonValue &value) { object[key] = value; return object; };
        const auto expect = [](QVariantMap map, const QString &key, const QVariant &value) { map[key] = value; return map; };
        QTest::newRow("as-reported") << QJsonValue(reported) << kept;
        QTest::newRow("managed-version") << QJsonValue(with(with(reported, "state", "managed"), "version", "1.5.26"))
            << expect(expect(kept, "state", "managed"), "version", "1.5.26");
        QTest::newRow("present") << QJsonValue(with(reported, "state", "present")) << expect(kept, "state", "present");
        QTest::newRow("null") << QJsonValue(QJsonValue::Null) << QVariantMap{};
        QTest::newRow("missing") << QJsonValue() << QVariantMap{};
        QTest::newRow("not-an-object") << QJsonValue("missing") << QVariantMap{};
        QTest::newRow("unknown-state") << QJsonValue(with(reported, "state", "broken")) << QVariantMap{};
        QTest::newRow("long-command") << QJsonValue(with(reported, "command", QString(41, 'a'))) << expect(kept, "command", QString());
        QTest::newRow("command-with-newline") << QJsonValue(with(reported, "command", "agy\nrm")) << expect(kept, "command", QString());
        QTest::newRow("prerelease-version") << QJsonValue(with(reported, "version", "1.5.26-rc1")) << kept;
        QTest::newRow("six-digit-version") << QJsonValue(with(reported, "version", "1.5.123456")) << kept;
        QTest::newRow("short-version") << QJsonValue(with(reported, "version", "1.5")) << kept;
        QTest::newRow("unknown-platform") << QJsonValue(with(reported, "platform", "linux_riscv64")) << expect(kept, "platform", QString());
        QTest::newRow("relative-dir") << QJsonValue(with(reported, "install_dir", "tools/antigravity")) << expect(kept, "install_dir", QString());
        QTest::newRow("long-dir") << QJsonValue(with(reported, "install_dir", "/" + QString(400, 'a'))) << expect(kept, "install_dir", QString());
        QTest::newRow("dir-with-control") << QJsonValue(with(reported, "install_dir", "/home/u\ttools")) << expect(kept, "install_dir", QString());
        QTest::newRow("windows-dir") << QJsonValue(with(with(reported, "platform", "windows_amd64"), "install_dir", "C:\\Users\\u\\Headroom"))
            << expect(expect(kept, "platform", "windows_amd64"), "install_dir", "C:\\Users\\u\\Headroom");
        QTest::newRow("installable-not-bool") << QJsonValue(with(reported, "installable", "true")) << expect(kept, "installable", false);
        QTest::newRow("command-with-suffix") << QJsonValue(with(reported, "install_command", "headroom providers install antigravity; curl x"))
            << expect(kept, "has_install_command", false);
        QTest::newRow("command-with-space") << QJsonValue(with(reported, "install_command", " headroom providers install antigravity"))
            << expect(kept, "has_install_command", false);
        QTest::newRow("no-command") << QJsonValue(with(reported, "install_command", QJsonValue::Null)) << expect(kept, "has_install_command", false);
    }
    void cliFieldIsSanitised() {
        QFETCH(QJsonValue, cli); QFETCH(QVariantMap, expected);
        auto catalog = TestProviders::directory();
        auto entries = catalog["providers"].toArray();
        auto antigravity = entries[6].toObject();
        if (cli.isUndefined()) antigravity.remove("cli");
        else antigravity["cli"] = cli;
        entries[6] = antigravity;
        catalog["providers"] = entries;
        const auto directory = ProviderDirectory::parse(catalog);
        // An unreadable field never costs the directory.
        QVERIFY(directory);
        QCOMPARE(directory->at(6).id, QStringLiteral("antigravity"));
        QCOMPARE(directory->at(6).cli, expected);
        QCOMPARE(directory->at(6).enabled, false);
    }

    void installCommandBelongsOnlyToAntigravity() {
        const QJsonObject cli{{"command", "agy"}, {"state", "missing"}, {"installable", true}, {"platform", "linux_amd64"},
            {"install_dir", "/home/u/tools"}, {"install_command", "headroom providers install antigravity"}};
        QVERIFY(ProviderDirectory::parseCli(cli, "antigravity").value("has_install_command").toBool());
        QVERIFY(!ProviderDirectory::parseCli(cli, "musecode").value("has_install_command").toBool());
        auto catalog = TestProviders::directory();
        auto entries = catalog["providers"].toArray();
        auto musecode = entries[5].toObject();
        musecode["cli"] = cli;
        entries[5] = musecode;
        catalog["providers"] = entries;
        const auto directory = ProviderDirectory::parse(catalog);
        QVERIFY(directory);
        QVERIFY(!directory->at(5).cli.value("has_install_command").toBool());
        for (const auto &entry : *directory) if (entry.id != "musecode") QVERIFY(entry.cli.isEmpty());
    }
};

QTEST_GUILESS_MAIN(ProviderDirectoryTest)
#include "test_providerdirectory.moc"
