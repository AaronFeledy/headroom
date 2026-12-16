#include "credittracker.h"
#include "usage.h"
#include "usagedetails.h"
#include <QCryptographicHash>
#include <QDateTime>
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QRegularExpression>
#include <QSaveFile>
#include <QSet>
#include <algorithm>
#include <cmath>
#include <utility>

namespace {
constexpr int MaxRecords = 256;
constexpr double MaxSafeAmount = 9007199254740991.0;
const QString ReadError = QStringLiteral("Credit history could not be read and will be replaced.");
const QString NewerError = QStringLiteral("Credit history was written by a newer Headroom version and is not saved this session.");
const QString SaveError = QStringLiteral("Credit history could not be saved.");

bool validKind(const QString &kind) {
    return kind == QStringLiteral("credits") || kind == QStringLiteral("usd");
}
bool validUnit(const QString &unit) {
    static const QRegularExpression pattern(QStringLiteral("\\A[A-Za-z0-9_]{1,32}\\z"));
    return pattern.match(unit).hasMatch();
}
}

CreditTracker::CreditTracker(QString path) : m_path(std::move(path)) {
    load();
}

QString CreditTracker::scopeHash(const QString &connectionScope, const QString &rowKey,
                                 const QString &kind, const QString &unit) {
    QByteArray payload("headroom/credit-tracker/v1");
    payload.append('\0');
    payload.append(connectionScope.toUtf8());
    payload.append('\0');
    payload.append(rowKey.toUtf8());
    payload.append('\0');
    payload.append(kind.toUtf8());
    payload.append('\0');
    payload.append(unit.toUtf8());
    const QByteArray digest = QCryptographicHash::hash(payload, QCryptographicHash::Sha256).toHex();
    return QString::fromLatin1(digest.left(32));
}

void CreditTracker::load() {
    if (m_path.isEmpty()) return;
    QFile file(m_path);
    if (!file.exists()) return;
    if (!file.open(QIODevice::ReadOnly) || file.size() > 1024 * 1024) {
        m_error = ReadError;
        return;
    }
    const QByteArray data = file.readAll();
    if (file.error() != QFileDevice::NoError) {
        m_error = ReadError;
        return;
    }
    QJsonParseError parseError;
    const QJsonDocument document = QJsonDocument::fromJson(data, &parseError);
    if (parseError.error != QJsonParseError::NoError || !document.isObject()) {
        m_error = ReadError;
        return;
    }
    const auto root = document.object();
    const auto version = root.value(QStringLiteral("schemaVersion"));
    if (!version.isDouble() || !std::isfinite(version.toDouble())
        || std::floor(version.toDouble()) != version.toDouble()) {
        m_error = ReadError;
        return;
    }
    if (version.toDouble() > 1) {
        m_readOnly = true;
        m_error = NewerError;
        return;
    }
    if (version.toDouble() != 1) {
        m_error = ReadError;
        return;
    }
    const auto records = root.value(QStringLiteral("records"));
    if (!records.isArray()) {
        m_error = ReadError;
        return;
    }
    static const QRegularExpression scopePattern(QStringLiteral("\\A[0-9a-f]{32}\\z"));
    for (const auto &entry : records.toArray()) {
        if (!entry.isObject()) continue;
        const auto object = entry.toObject();
        const QString scope = object.value(QStringLiteral("scope")).toString();
        const QString kind = object.value(QStringLiteral("kind")).toString();
        const QString unit = object.value(QStringLiteral("unit")).toString();
        const auto amountVal = object.value(QStringLiteral("amount"));
        const auto updatedVal = object.value(QStringLiteral("updatedAt"));
        if (!scopePattern.match(scope).hasMatch() || !validKind(kind) || !validUnit(unit)) continue;
        if (!amountVal.isDouble()) continue;
        const double amount = amountVal.toDouble();
        if (!std::isfinite(amount) || amount < 0.0 || amount > MaxSafeAmount) continue;
        if (kind == QStringLiteral("usd") && std::floor(amount) != amount) continue;
        const qint64 updatedAt = updatedVal.isDouble() && std::isfinite(updatedVal.toDouble())
            ? static_cast<qint64>(updatedVal.toDouble()) : 0;
        m_records.insert(scope, {scope, kind, unit, amount, updatedAt});
    }
}

bool CreditTracker::save() {
    if (!QDir().mkpath(QFileInfo(m_path).absolutePath())) {
        m_error = SaveError;
        return false;
    }
    QList<Record> ordered = m_records.values();
    std::sort(ordered.begin(), ordered.end(), [](const Record &a, const Record &b) {
        if (a.updatedAt != b.updatedAt) return a.updatedAt > b.updatedAt;
        return a.scope < b.scope;
    });
    if (ordered.size() > MaxRecords) {
        for (int i = MaxRecords; i < ordered.size(); ++i) m_records.remove(ordered[i].scope);
        ordered.resize(MaxRecords);
    }
    QJsonArray records;
    for (const auto &record : ordered) {
        records.append(QJsonObject{
            {QStringLiteral("scope"), record.scope},
            {QStringLiteral("kind"), record.kind},
            {QStringLiteral("unit"), record.unit},
            {QStringLiteral("amount"), record.amount},
            {QStringLiteral("updatedAt"), record.updatedAt},
        });
    }
    QSaveFile file(m_path);
    if (!file.open(QIODevice::WriteOnly)) {
        m_error = SaveError;
        return false;
    }
#ifndef Q_OS_WIN
    if (!file.setPermissions(QFileDevice::ReadOwner | QFileDevice::WriteOwner)) {
        file.cancelWriting();
        m_error = SaveError;
        return false;
    }
#endif
    const QByteArray data = QJsonDocument(QJsonObject{
        {QStringLiteral("schemaVersion"), 1},
        {QStringLiteral("records"), records},
    }).toJson(QJsonDocument::Compact);
    if (file.write(data) != data.size() || !file.commit()) {
        m_error = SaveError;
        return false;
    }
    m_error.clear();
    return true;
}

void CreditTracker::flush() {
    if (m_dirty) m_dirty = !m_path.isEmpty() && !m_readOnly && !save();
}

bool CreditTracker::observeProviders(const QVariantList &providers, const QString &connectionScope) {
    bool changed = false;
    const qint64 now = QDateTime::currentSecsSinceEpoch();
    QSet<QString> seenNames;

    for (const auto &value : providers) {
        const auto provider = value.toMap();
        const QString name = provider.value(QStringLiteral("provider_name")).toString();
        if (name.isEmpty()) continue;
        seenNames.insert(name);

        const QVariantMap info = Usage::creditInfo(provider);
        const bool trackable = provider.value(QStringLiteral("is_success")).toBool()
            && info.value(QStringLiteral("known")).toBool()
            && !info.value(QStringLiteral("unlimited")).toBool()
            && !info.value(QStringLiteral("stale")).toBool();
        if (!trackable) {
            if (m_pending.remove(name) > 0) changed = true;
            continue;
        }

        const QString kind = info.value(QStringLiteral("kind")).toString();
        const QString unit = info.value(QStringLiteral("unit")).toString();
        const double current = info.value(QStringLiteral("amount")).toDouble();
        if (!validKind(kind) || !validUnit(unit) || !std::isfinite(current) || current < 0.0 || current > MaxSafeAmount) {
            if (m_pending.remove(name) > 0) changed = true;
            continue;
        }

        const QString scope = scopeHash(connectionScope, Usage::rowKey(provider), kind, unit);
        const auto existing = m_records.constFind(scope);
        if (existing == m_records.cend()) {
            m_records.insert(scope, {scope, kind, unit, current, now});
            m_dirty = true;
            if (m_pending.remove(name) > 0) changed = true;
            continue;
        }

        const double delta = current - existing->amount;
        const QString text = Usage::formatCreditDelta(delta, kind);
        if (text.isEmpty()) {
            if (m_pending.remove(name) > 0) changed = true;
            continue;
        }

        const auto prev = m_pending.constFind(name);
        if (prev == m_pending.cend() || prev->scope != scope || prev->text != text || prev->current != current) {
            m_pending.insert(name, {scope, kind, unit, delta, current, text});
            changed = true;
        }
    }

    for (auto it = m_pending.begin(); it != m_pending.end();) {
        if (seenNames.contains(it.key())) ++it;
        else {
            it = m_pending.erase(it);
            changed = true;
        }
    }

    flush();
    return changed;
}

QVariantMap CreditTracker::claimDelta(const QString &providerName) {
    const auto it = m_pending.find(providerName);
    if (it == m_pending.end()) return {};
    const Pending claimed = it.value();
    m_pending.erase(it);
    m_records.insert(claimed.scope, {claimed.scope, claimed.kind, claimed.unit, claimed.current, QDateTime::currentSecsSinceEpoch()});
    m_dirty = true;
    flush();
    return {
        {QStringLiteral("delta"), claimed.delta},
        {QStringLiteral("positive"), claimed.delta > 0.0},
        {QStringLiteral("text"), claimed.text},
        {QStringLiteral("kind"), claimed.kind},
        {QStringLiteral("unit"), claimed.unit},
    };
}

QVariantMap CreditTracker::pendingDelta(const QString &providerName) const {
    const auto it = m_pending.constFind(providerName);
    if (it == m_pending.cend()) return {};
    const Pending &pending = it.value();
    return {
        {QStringLiteral("delta"), pending.delta},
        {QStringLiteral("positive"), pending.delta > 0.0},
        {QStringLiteral("text"), pending.text},
        {QStringLiteral("kind"), pending.kind},
        {QStringLiteral("unit"), pending.unit},
    };
}

void CreditTracker::clearPending() {
    m_pending.clear();
}
