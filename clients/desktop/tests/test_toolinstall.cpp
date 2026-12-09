#include "toolinstall.h"
#include "updateservice.h"
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>
#include "statemachine_assertions.h"

namespace {
const QString unconfirmedText = QStringLiteral("The installer stopped before reporting a result, so the outcome is unknown. "
    "Headroom is checking whether agy is installed.");
}

class ToolInstallTest final : public QObject {
    Q_OBJECT
    QTemporaryDir m_dir;
    QString m_helper;
    QString recordPath() const { return m_dir.filePath("record.jsonl"); }
    QString expectDir(const QString &script) const { return QDir(m_dir.path()).filePath("tools/" + script); }
    ToolInstallOptions options(std::function<bool()> gate = [] { return true; }) const {
        ToolInstallOptions value;
        value.applicationPath = QDir(m_dir.path()).filePath("headroom");
        value.gate = std::move(gate);
        value.cancelGraceMs = 300;
        value.watchdogMs = 10000;
        return value;
    }
    QList<QJsonObject> records() const {
        QFile file(recordPath());
        if (!file.open(QIODevice::ReadOnly)) return {};
        QList<QJsonObject> result;
        for (const auto &line : file.readAll().split('\n'))
            if (!line.isEmpty()) result << QJsonDocument::fromJson(line).object();
        return result;
    }
    // Runs one scripted helper to its end and returns the states it passed through.
    QStringList run(ToolInstallService &service, const QString &script) {
        QStringList states{service.state()};
        connect(&service, &ToolInstallService::changed, &service, [&] {
            if (states.last() != service.state()) states << service.state();
        });
        QSignalSpy finished(&service, &ToolInstallService::finished);
        if (!service.start("antigravity", expectDir(script))) return {};
        finished.wait(10000);
        disconnect(&service, &ToolInstallService::changed, &service, nullptr);
        return states;
    }
private slots:
    void initTestCase() {
        QVERIFY(m_dir.isValid());
#ifdef Q_OS_WIN
        m_helper = m_dir.filePath("headroom-cli.exe");
#else
        m_helper = m_dir.filePath("headroom-cli");
#endif
        QVERIFY(QFile::copy(QStringLiteral(TOOL_INSTALL_FIXTURE_PATH), m_helper));
    }
    void init() {
        failOnStateMachineWarning();
        QFile::remove(recordPath());
        qputenv("HEADROOM_TOOL_FIXTURE_RECORD", recordPath().toUtf8());
    }
    void cleanup() { qunsetenv("HEADROOM_TOOL_FIXTURE_RECORD"); }

    void installReportsProgressAndItsOutcome() {
        ToolInstallService service(options());
        QVERIFY(service.available());
        QStringList texts;
        connect(&service, &ToolInstallService::changed, &service, [&] {
            if (texts.isEmpty() || texts.last() != service.statusText()) texts << service.statusText();
        });
        QCOMPARE(run(service, "installed"), (QStringList{"idle", "running", "succeeded"}));
        QVERIFY(texts.contains("Checking Google's release…"));
        QVERIFY(texts.contains("Downloading agy… 50 of 127 MB"));
        QVERIFY(texts.contains("Unpacking…"));
        QVERIFY(texts.contains("Finishing…"));
        QCOMPARE(service.statusText(), QStringLiteral("Installed agy 1.5.26. The first reading can take a minute or two."));
        QCOMPARE(service.bytesDone(), 52428800);
        QCOMPARE(service.bytesTotal(), 133000000);
        QCOMPARE(service.providerId(), QStringLiteral("antigravity"));
        service.dismiss();
        QCOMPARE(service.state(), QStringLiteral("idle"));
        QVERIFY(service.providerId().isEmpty());
    }

    void outcomesUseTheirOwnText_data() {
        QTest::addColumn<QString>("script"); QTest::addColumn<QString>("state"); QTest::addColumn<QString>("text");
        QTest::newRow("updated") << "updated" << "succeeded" << "Updated agy to 1.5.27. Headroom uses it at the next reading.";
        QTest::newRow("current") << "current" << "succeeded" << "agy 1.5.26 is already the latest release.";
        QTest::newRow("not-durable") << "not-durable" << "succeeded"
            << "Installed agy 1.5.26. The first reading can take a minute or two. Headroom couldn't confirm it is safely on disk.";
        QTest::newRow("durable-missing") << "no-durable" << "succeeded" << "Updated agy to 1.5.26. Headroom uses it at the next reading.";
        QTest::newRow("unknown-event") << "unknown-event" << "succeeded"
            << "Installed agy 1.5.26. The first reading can take a minute or two.";
        const QList<QPair<QString, QString>> failures{
            {"busy", "Another agy installation is running. Try again when it finishes."},
            {"other_location", "This server keeps its tools somewhere else, so installing from here wouldn't help. Run the command on the computer running the server."},
            {"unsupported_platform", "Google doesn't publish agy for this computer."},
            {"manifest_unavailable", "Couldn't download agy from Google. Check your connection and any proxy, then try again."},
            {"download_failed", "Couldn't download agy from Google. Check your connection and any proxy, then try again."},
            {"manifest_invalid", "Google's release list wasn't in the expected format, so nothing was installed. Update Headroom, then try again."},
            {"checksum_mismatch", "The download didn't match Google's checksum, so nothing was installed. Try again."},
            {"archive_invalid", "The download wasn't the expected agy package, so nothing was installed."},
            {"no_space", "Not enough free disk space. Installing agy needs about 1.3 GB free."},
            {"unsafe_directory", "Headroom's tools folder, or a folder above it, can be changed by another user or isn't a regular folder, so nothing was installed. Run headroom providers install antigravity in a terminal to see which folder."},
            {"write_failed", "Couldn't write to Headroom's tools folder. Check its permissions and free space, then try again."},
            {"something_new", "agy wasn't installed. Nothing was changed. Try again."}};
        for (const auto &[code, text] : failures) QTest::newRow(qPrintable(code)) << "failed-" + code << "failed" << text;
        QTest::newRow("cancelled") << "failed-cancelled" << "cancelled" << "Installation cancelled. Nothing was changed.";
    }
    void outcomesUseTheirOwnText() {
        QFETCH(QString, script); QFETCH(QString, state); QFETCH(QString, text);
        ToolInstallService service(options());
        QCOMPARE(run(service, script).last(), state);
        QCOMPARE(service.statusText(), text);
    }

    void downloadWithoutATotalShowsOnlyBytesDone() {
        ToolInstallService service(options());
        QSignalSpy finished(&service, &ToolInstallService::finished);
        QVERIFY(service.start("antigravity", expectDir("unknown-total")));
        QTRY_COMPARE(service.statusText(), QStringLiteral("Downloading agy… 10 MB"));
        QCOMPARE(service.bytesTotal(), -1);
        QVERIFY(finished.wait(10000));
    }

    void anythingOutsideTheProtocolLeavesTheOutcomeUnknown_data() {
        QTest::addColumn<QString>("script");
        for (const auto *script : {"oversized", "garbage", "no-terminal", "wrong-schema", "twice", "unterminated"})
            QTest::newRow(script) << QString::fromLatin1(script);
    }
    void anythingOutsideTheProtocolLeavesTheOutcomeUnknown() {
        QFETCH(QString, script);
        ToolInstallService service(options());
        QCOMPARE(run(service, script), (QStringList{"idle", "running", "unconfirmed"}));
        QCOMPARE(service.statusText(), unconfirmedText);
        QVERIFY(!service.statusText().contains("Nothing was changed"));
    }

    void cancelClosesStdin_data() {
        QTest::addColumn<QString>("script"); QTest::addColumn<QString>("state"); QTest::addColumn<QString>("text");
        QTest::newRow("honoured") << "cancellable" << "cancelled" << "Installation cancelled. Nothing was changed.";
        QTest::newRow("pointer-already-switched") << "cancel-after-switch" << "succeeded"
            << "Installed agy 1.5.26. The first reading can take a minute or two.";
        QTest::newRow("ignored-then-killed") << "stubborn" << "unconfirmed" << unconfirmedText;
    }
    void cancelClosesStdin() {
        QFETCH(QString, script); QFETCH(QString, state); QFETCH(QString, text);
        ToolInstallService service(options());
        QSignalSpy finished(&service, &ToolInstallService::finished);
        QVERIFY(service.start("antigravity", expectDir(script)));
        QTRY_VERIFY(service.statusText().startsWith("Downloading"));
        service.cancel();
        QVERIFY(finished.wait(10000));
        QCOMPARE(service.state(), state);
        QCOMPARE(service.statusText(), text);
    }

    void watchdogEndsAHelperThatNeverFinishes() {
        auto config = options(); config.watchdogMs = 300;
        ToolInstallService service(config);
        QCOMPARE(run(service, "stubborn").last(), QStringLiteral("unconfirmed"));
        QCOMPARE(service.statusText(), unconfirmedText);
    }

    void helperGetsExactArgumentsAndAScrubbedEnvironment() {
        const QStringList secrets{"USAGE_AUTH_TOKEN", "USAGE_CONFIG", "HEADROOM_AUTH_TOKEN", "HEADROOM_AUTH_TOKEN_FILE",
            "HEADROOM_CREDENTIAL_SNAPSHOT_ROOT", "HEADROOM_PUBLIC_LAUNCHER_PID", "HEADROOM_PUBLIC_LAUNCHER_PATH",
            "HEADROOM_PUBLIC_LAUNCHER_TOKEN"};
        for (const auto &name : secrets) qputenv(name.toLatin1(), "synthetic-secret");
        qputenv("HEADROOM_INSTALL_ROOT", m_dir.path().toUtf8());
        ToolInstallService service(options());
        const auto states = run(service, "installed");
        for (const auto &name : secrets) qunsetenv(name.toLatin1());
        qunsetenv("HEADROOM_INSTALL_ROOT");
        QCOMPARE(states.last(), QStringLiteral("succeeded"));
        const auto seen = records();
        QCOMPARE(seen.size(), 1);
        QCOMPARE(seen.first()["environment"].toArray(), QJsonArray{"HEADROOM_INSTALL_ROOT"});
        QCOMPARE(seen.first()["arguments"].toArray(), QJsonArray::fromStringList({"providers", "install", "antigravity", "--yes",
            "--progress-json", "--expect-dir", expectDir("installed")}));
    }

    void refusesWhatItMustNotRun() {
        bool open = false;
        ToolInstallService closed(options([&] { return open; }));
        QVERIFY(!closed.available());
        QVERIFY(!closed.start("antigravity", expectDir("installed")));
        QCOMPARE(closed.state(), QStringLiteral("idle"));
        open = true;
        QVERIFY(closed.available());

        auto elsewhere = options();
        elsewhere.applicationPath = QDir(m_dir.path()).filePath("nowhere/headroom");
        ToolInstallService missing(elsewhere);
        QVERIFY(!missing.available());
        QVERIFY(!missing.start("antigravity", expectDir("installed")));

        ToolInstallService service(options());
        QVERIFY(!service.start("musecode", expectDir("installed")));
        QVERIFY(!service.start("antigravity", "tools/installed"));
        QVERIFY(!service.start("antigravity", expectDir("installed") + QChar(0x0a)));
        QVERIFY(!service.start("antigravity", expectDir(QString(400, 'x'))));
        QCOMPARE(service.state(), QStringLiteral("idle"));
        QTest::qWait(100);
        QVERIFY(records().isEmpty());

        QSignalSpy finished(&service, &ToolInstallService::finished);
        QVERIFY(service.start("antigravity", expectDir("cancellable")));
        QVERIFY(!service.start("antigravity", expectDir("installed")));
        service.cancel();
        QVERIFY(finished.wait(10000));
        QCOMPARE(records().size(), 1);
    }

    void gateFollowsTheVerifiedHelper() {
        QTemporaryDir root; QVERIFY(root.isValid());
        const QString canonical = QFileInfo(root.path()).canonicalFilePath();
        const QString updateRecord = root.filePath("update-record");
        UpdateServiceOptions updateOptions;
        updateOptions.managerPath = QStringLiteral(UPDATE_FIXTURE_PATH);
        updateOptions.installRoot = canonical;
        updateOptions.launcherPath = QDir(canonical).filePath("headroom");
        updateOptions.packageVersion = QStringLiteral("0.1.0");
        updateOptions.timeoutMs = 5000;
        updateOptions.fixtureIdentity = true;
        QCoreApplication::setApplicationVersion(QStringLiteral("0.1.0"));
        qputenv("HEADROOM_UPDATE_FIXTURE_RECORD", updateRecord.toUtf8());
        qputenv("HEADROOM_UPDATE_FIXTURE_CLI", m_helper.toUtf8());
        qputenv("HEADROOM_UPDATE_FIXTURE_MISSING", "1");
        {
            UpdateService incomplete(true, updateOptions);
            QTRY_VERIFY(incomplete.publicUpdatesAllowed());
            QVERIFY(!incomplete.verifiedCliAvailable());
            ToolInstallService service(options([&] { return incomplete.verifiedCliAvailable() && !incomplete.busy(); }));
            QVERIFY(!service.available());
            QVERIFY(!service.start("antigravity", expectDir("installed")));
            QCOMPARE(service.state(), QStringLiteral("idle"));
        }
        qunsetenv("HEADROOM_UPDATE_FIXTURE_MISSING");
        UpdateService complete(true, updateOptions);
        QTRY_VERIFY(complete.verifiedCliAvailable());
        ToolInstallService service(options([&] { return complete.verifiedCliAvailable() && !complete.busy(); }));
        QVERIFY(service.available());
        // Between offering and confirming, an update starts: the confirm starts nothing.
        qputenv("HEADROOM_UPDATE_FIXTURE_MODE", "hang");
        complete.checkForUpdates();
        QTRY_VERIFY(complete.busy());
        QVERIFY(!service.available());
        QVERIFY(!service.start("antigravity", expectDir("installed")));
        QCOMPARE(service.state(), QStringLiteral("idle"));
        complete.cancel();
        QTRY_VERIFY(!complete.busy());
        complete.setPublicTrafficAllowed(false);
        QVERIFY(!complete.verifiedCliAvailable());
        QVERIFY(!service.start("antigravity", expectDir("installed")));
        QTest::qWait(100);
        QVERIFY(records().isEmpty());
        for (const auto *name : {"HEADROOM_UPDATE_FIXTURE_RECORD", "HEADROOM_UPDATE_FIXTURE_CLI", "HEADROOM_UPDATE_FIXTURE_MODE"})
            qunsetenv(name);
    }
};

QTEST_GUILESS_MAIN(ToolInstallTest)
#include "test_toolinstall.moc"
