#include "reminderledger.h"
#include <QFile>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QTemporaryDir>
#include <QtTest>
#include "statemachine_assertions.h"

class ReminderLedgerTest : public QObject {
    Q_OBJECT
private slots:
    void init() {
        failOnStateMachineWarning();
    }
    void failedSaveIsRetried() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        // A file where the ledger's directory belongs makes every write fail.
        QFile blocker(dir.filePath("state"));
        QVERIFY(blocker.open(QIODevice::WriteOnly)); blocker.close();
        const QString path = dir.filePath("state/settings.reminders.json");
        ReminderLedger ledger(path);
        ledger.add({QString(32, 'a'), "expiry", "", 1800000000000, 3});
        ledger.flush();
        const QString failure = ledger.error();
        QVERIFY(!failure.isEmpty());
        // A persistent failure retries with the same error, which the controller logs once.
        ledger.flush();
        QCOMPARE(ledger.error(), failure);
        QVERIFY(!QFileInfo::exists(path));
        QVERIFY(QFile::remove(blocker.fileName()));
        // Nothing changed since the failure, but the record was never saved.
        ledger.flush();
        QVERIFY(ledger.error().isEmpty());
        QCOMPARE(ReminderLedger(path).records().size(), 1);
    }
    void reloadAcceptsOnlyWellFormedMetersForEachRecordType() {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        QFile file(dir.filePath("reminders.json"));
        const QString longestWeekly = QString("weekly_") + QString(121, 'x');
        const auto record = [](const QString &type, const QString &meter) {
            return QJsonObject{{"scope", QString(32, 'a')}, {"type", type}, {"meter", meter},
                {"boundary", 1800000000000LL}, {"phases", 1}};
        };
        const QJsonArray records{
            record("session", "session_Bad!"), record("session", "session_"),
            record("session", "weekly_x"), record("unused", "session_x"),
            record("unused", longestWeekly + 'x'), record("expiry", "weekly"),
            record("session", "session_claude_gpt"), record("unused", longestWeekly),
            record("session", "session"), record("unused", "weekly"), record("expiry", "")
        };
        const auto bytes = QJsonDocument(QJsonObject{{"schemaVersion", 1}, {"records", records}}).toJson();
        QVERIFY(file.open(QIODevice::WriteOnly));
        QCOMPARE(file.write(bytes), bytes.size());
        file.close();

        const ReminderLedger reloaded(file.fileName());
        QVERIFY(reloaded.error().isEmpty());
        QStringList meters;
        for (const auto &entry : reloaded.records()) meters.append(entry.meter);
        meters.sort();
        QCOMPARE(meters, (QStringList{"", "session", "session_claude_gpt", "weekly", longestWeekly}));
    }
};
QTEST_MAIN(ReminderLedgerTest)
#include "test_reminderledger.moc"
