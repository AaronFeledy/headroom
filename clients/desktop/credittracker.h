#pragma once
#include <QHash>
#include <QString>
#include <QVariantList>
#include <QVariantMap>

// Persists each provider row's last-viewed credit balance beside settings.json
// and computes pending +# / -# deltas when balances change while the UI is
// closed or while the user is actively viewing the dashboard.
class CreditTracker {
public:
    explicit CreditTracker(QString path = {});

    // Inspects a freshly accepted usage snapshot and updates pending deltas
    // against persisted last-viewed baselines. Returns true when pending deltas
    // changed. Never mutates baselines for failed, stale, or unknown readings.
    bool observeProviders(const QVariantList &providers, const QString &connectionScope);

    // Claims and commits the pending delta for providerName once its card is
    // visible to the user, advancing the persisted baseline to the current
    // balance so reopening with no further change will not replay the animation.
    QVariantMap claimDelta(const QString &providerName);

    // Non-destructive inspection of any unclaimed delta for providerName.
    QVariantMap pendingDelta(const QString &providerName) const;

    // Drops unclaimed in-memory deltas (e.g. when switching server connections).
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
