#pragma once
#include <QJsonValue>
#include <QVariantMap>
#include <QStringList>
#include <QDateTime>

namespace Usage {
// Whitelist the additive contract independently of the required usage fields.
QJsonValue normalizeDetails(const QJsonValue &value);
QStringList detailRows(const QVariantMap &provider,
                       const QDateTime &now = QDateTime::currentDateTimeUtc());
QStringList detailSummary(const QVariantMap &provider,
                          const QDateTime &now = QDateTime::currentDateTimeUtc());
// Unified credit balance metadata across all providers (non-USD credit balances,
// USD prepaid balances, and legacy status-only credit buckets).
QVariantMap creditInfo(const QVariantMap &provider);
QString formatCreditNumber(double value);
QString formatUsdMinor(qint64 cents);
QString formatCreditDelta(double delta, const QString &kind);
}
