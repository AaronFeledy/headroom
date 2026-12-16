#pragma once
#include <QHash>
#include <QString>
#include <QVariantList>
#include <QVariantMap>

// Persists each provider row's last-viewed credit balance beside settings.json.
// Baselines advance only when a delta is claimed by a visible card.
class CreditTracker {
public:
    explicit CreditTracker(QString path = {});

    // Returns true when pending deltas changed.
    bool observeProviders(const QVariantList &providers, const QString &connectionScope);
    QVariantMap claimDelta(const QString &providerName);
    QVariantMap pendingDelta(const QString &providerName) const;
    void clearPending();

    QString error() const { return m_error; }
    bool isReadOnly() const { return m_readOnly; }

private:
    struct Record {
        QString scope;
        QString kind;
        QString unit;
        double amount = 0.0;
        qint64 updatedAt = 0;
    };
    struct Pending {
        QString scope;
        QString kind;
        QString unit;
        double delta = 0.0;
        double current = 0.0;
        QString text;
    };

    static QString scopeHash(const QString &connectionScope, const QString &rowKey,
                             const QString &kind, const QString &unit);
    void load();
    bool save();
    void flush();

    QString m_path;
    QString m_error;
    bool m_readOnly = false;
    bool m_dirty = false;
    QHash<QString, Record> m_records;
    QHash<QString, Pending> m_pending;
};
