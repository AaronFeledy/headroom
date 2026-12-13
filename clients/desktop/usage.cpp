#include "usage.h"
#include "usagedetails.h"
#include "sshnetwork.h"
#include <QDateTime>
#include <QTimeZone>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QSet>
#include <QRegularExpression>
#include <QUuid>
#include <algorithm>
#include <cmath>

namespace {
QJsonObject normalizeFetchDiagnostics(const QJsonValue &value) {
    if (!value.isObject()) return {};
    const auto input = value.toObject();
    QJsonObject result;
    for (const auto &field : {"next_attempt_at", "retry_after", "cooldown_until"}) {
        const auto v = input[field];
        if (!v.isString() || v.toString().size() > 64) continue;
        const auto time = QDateTime::fromString(v.toString(), Qt::ISODateWithMs);
        if (time.isValid()) result[field] = time.toUTC().toString(Qt::ISODateWithMs);
    }
    if (!result.contains("next_attempt_at")) return {};
    const auto operation = input["operation"].toString();
    if (QStringList{"usage", "reset_status", "profile"}.contains(operation)) result["operation"] = operation;
    const auto source = input["cooldown_source"].toString();
    if (QStringList{"retry_after", "backoff"}.contains(source)) result["cooldown_source"] = source;
    const auto status = input["http_status"];
    const double code = status.toDouble(-1);
    if (status.isDouble() && std::isfinite(code) && code >= 100 && code <= 599 && std::floor(code) == code)
        result["http_status"] = int(code);
    return result;
}

// The grant a redemption of one kind would spend right now. It is optional
// metadata: absent, null, or malformed becomes null for that kind and never
// invalidates the kind list. Unknown keys are dropped; the label may be
// empty, but an over-long or non-string label is malformed.
QJsonValue normalizeResetKindNext(const QJsonObject &kind) {
    const auto value = kind["next"];
    if (!value.isObject()) return QJsonValue(QJsonValue::Null);
    const auto grant = value.toObject();
    const auto label = grant["label"];
    const auto expires = grant["expires_at"];
    if (!label.isString() || label.toString().toUcs4().size() > 200
        || (!expires.isNull() && !expires.isUndefined() && !expires.isString()))
        return QJsonValue(QJsonValue::Null);
    return QJsonObject{{"label", label},
        {"expires_at", expires.isString() ? expires : QJsonValue(QJsonValue::Null)}};
}

// The additive kind breakdown is all-or-nothing: one malformed entry makes
// the whole list unknown, while the rest of the reset-credit object survives.
// Unknown keys inside an entry are dropped instead of being forwarded.
QJsonValue normalizeResetKinds(const QJsonValue &value) {
    if (!value.isArray()) return QJsonValue(QJsonValue::Null);
    const auto input = value.toArray();
    if (input.size() > 8) return QJsonValue(QJsonValue::Null);
    static const QRegularExpression idPattern(QStringLiteral("\\A[a-z0-9_]{1,32}\\z"));
    static const QRegularExpression refillPattern(QStringLiteral("\\A[a-z0-9_]{1,64}\\z"));
    constexpr double maxSafeInteger = 9007199254740991.0;
    QSet<QString> ids;
    QJsonArray result;
    for (const auto &entry : input) {
        if (!entry.isObject()) return QJsonValue(QJsonValue::Null);
        const auto kind = entry.toObject();
        const auto id = kind["id"];
        const auto label = kind["label"];
        const auto countValue = kind["available_count"];
        const double count = countValue.toDouble(-1);
        const auto refills = kind["refills"];
        const auto givesBack = kind["gives_back_weekly"];
        const auto expires = kind["expires_at"];
        const QString labelText = label.toString();
        if (!id.isString() || !idPattern.match(id.toString()).hasMatch() || ids.contains(id.toString())
            || !label.isString() || labelText.trimmed().isEmpty() || labelText.toUcs4().size() > 64
            || !countValue.isDouble() || !std::isfinite(count) || count < 0
            || count > maxSafeInteger || std::floor(count) != count
            || !kind["usable_now"].isBool()
            || !refills.isArray() || refills.toArray().size() > 12
            || (!givesBack.isUndefined() && !givesBack.isBool())
            || (!expires.isNull() && !expires.isUndefined() && !expires.isString()))
            return QJsonValue(QJsonValue::Null);
        for (const auto &refill : refills.toArray()) {
            if (!refill.isString() || !refillPattern.match(refill.toString()).hasMatch())
                return QJsonValue(QJsonValue::Null);
        }
        ids.insert(id.toString());
        result.append(QJsonObject{{"id", id}, {"label", label}, {"available_count", count},
            {"usable_now", kind["usable_now"]}, {"refills", refills},
            {"gives_back_weekly", givesBack.toBool(false)},
            {"expires_at", expires.isString() ? expires : QJsonValue(QJsonValue::Null)},
            {"next", normalizeResetKindNext(kind)}});
    }
    return result;
}

// The server-owned automatic reset is all-or-nothing: one malformed field
// makes the whole state unavailable, so the desktop never offers an arm the
// server cannot honour. Unknown keys are dropped instead of being forwarded.
QJsonValue normalizeResetAutomationEvent(const QJsonValue &value) {
    if (!value.isObject()) return QJsonValue(QJsonValue::Null);
    const auto event = value.toObject();
    const auto at = event["at"];
    const auto name = event["event"];
    static const QStringList names{"requested", "completed", "failed", "canceled"};
    if (!at.isString() || !name.isString() || !names.contains(name.toString()))
        return QJsonValue(QJsonValue::Null);
    const auto optionalString = [](const QJsonValue &field) {
        return field.isString() ? field : QJsonValue(QJsonValue::Null);
    };
    for (const auto &field : {"outcome", "reason", "kind"}) {
        const auto value = event[field];
        if (!value.isUndefined() && !value.isNull() && !value.isString())
            return QJsonValue(QJsonValue::Null);
    }
    return QJsonObject{{"at", at}, {"event", name},
        {"outcome", optionalString(event["outcome"])},
        {"reason", optionalString(event["reason"])},
        {"kind", optionalString(event["kind"])}};
}

QJsonValue normalizeResetAutomation(const QJsonValue &value) {
    if (!value.isObject()) return QJsonValue(QJsonValue::Null);
    const auto input = value.toObject();
    if (!input["armed"].isBool()) return QJsonValue(QJsonValue::Null);
    for (const auto &field : {"armed_at", "window_ends_at"}) {
        const auto fieldValue = input[field];
        if (!fieldValue.isUndefined() && !fieldValue.isNull() && !fieldValue.isString())
            return QJsonValue(QJsonValue::Null);
    }
    const auto optionalString = [](const QJsonValue &field) {
        return field.isString() ? field : QJsonValue(QJsonValue::Null);
    };
    QJsonValue kinds(QJsonValue::Null);
    const auto kindsValue = input["kinds"];
    if (!kindsValue.isUndefined() && !kindsValue.isNull()) {
        static const QRegularExpression idPattern(QStringLiteral("\\A[a-z0-9_]{1,32}\\z"));
        if (!kindsValue.isArray() || kindsValue.toArray().size() > 8)
            return QJsonValue(QJsonValue::Null);
        for (const auto &entry : kindsValue.toArray()) {
            if (!entry.isString() || !idPattern.match(entry.toString()).hasMatch())
                return QJsonValue(QJsonValue::Null);
        }
        kinds = kindsValue;
    }
    const auto fingerprint = input["account_fingerprint"];
    if (!fingerprint.isUndefined() && !fingerprint.isNull()) {
        static const QRegularExpression fingerprintPattern(QStringLiteral("^[0-9a-f]{64}$"));
        if (!fingerprint.isString() || fingerprint.toString().size() != 64
            || !fingerprintPattern.match(fingerprint.toString()).hasMatch())
            return QJsonValue(QJsonValue::Null);
    }
    QJsonValue lastEvent(QJsonValue::Null);
    const auto eventValue = input["last_event"];
    if (!eventValue.isUndefined() && !eventValue.isNull()) {
        lastEvent = normalizeResetAutomationEvent(eventValue);
        if (lastEvent.isNull()) return QJsonValue(QJsonValue::Null);
    }
    return QJsonObject{{"armed", input["armed"]},
        {"armed_at", optionalString(input["armed_at"])},
        {"window_ends_at", optionalString(input["window_ends_at"])},
        {"kinds", kinds}, {"account_fingerprint", optionalString(fingerprint)},
        {"last_event", lastEvent}};
}
}

bool Usage::isPercent(const QVariantMap &bucket) {
    const auto measurement = bucket.value("measurement");
    if (measurement.isValid() && !measurement.isNull()) return measurement.toString() == "percent";
    const QString status = bucket["status_text"].toString();
    return !(bucket["id"] == "on_demand" && bucket["utilization"].toDouble() <= 0
        && !status.isEmpty() && !status.contains(" / "));
}

QString Usage::displayName(const QString &provider) {
    if (provider.compare("Codex", Qt::CaseInsensitive) == 0) return QString("ChatGPT");
    if (provider.compare("OpenCodeGo", Qt::CaseInsensitive) == 0) return QString("OpenCode Go");
    if (provider.compare("MuseCode", Qt::CaseInsensitive) == 0) return QString("Muse Code");
    return provider;
}

QString Usage::providerType(const QVariantMap &provider) {
    const auto type = provider.value("provider_type");
    return type.metaType().id() == QMetaType::QString && !type.toString().isEmpty()
        ? type.toString() : provider.value("provider_name").toString();
}

QString Usage::rowKey(const QVariantMap &row) {
    return row.value("account").isNull() ? row.value("provider_name").toString()
        : providerType(row) + ":" + row.value("account").toMap().value("id").toString();
}

bool Usage::isAbsent(const QVariantMap &row) {
    const auto presence = row.value("account_presence");
    return presence.metaType().id() == QMetaType::QString && presence.toString() == "absent";
}

QUrl Usage::endpoint(const QString &base) {
    QUrl ssh;
    if (SshTransport::parseAddress(base.trimmed(), &ssh)) {
        ssh.setPath(QStringLiteral("/api/v1/usage"));
        return ssh;
    }
    const QUrl url(base.trimmed(), QUrl::StrictMode);
    if (!url.isValid() || (url.scheme() != "http" && url.scheme() != "https") || url.host().isEmpty()
        || !url.userInfo().isEmpty() || url.hasQuery() || url.hasFragment()) return {};
    QUrl result(url);
    result.setPath(url.path().remove(QRegularExpression("/+$")) + "/api/v1/usage");
    return result;
}

QUrl Usage::refreshEndpoint(const QString &base) {
    QUrl url = endpoint(base);
    if (url.isEmpty()) return {};
    url.setPath(url.path() + QStringLiteral("/refresh"));
    return url;
}

namespace {
bool validHistory(const QJsonObject &bucket) {
    const auto history = bucket["history"].toObject();
    const auto points = history["points"].toArray();
    const auto start = history["start"].toInteger();
    const auto end = history["end"].toInteger();
    const auto reset = QDateTime::fromString(bucket["resets_at"].toString(), Qt::ISODateWithMs);
    if (points.size() < 2 || points.size() > 48 || start <= 0 || end <= start || end - start > 366 * 86400
        || !reset.isValid() || qAbs(reset.toSecsSinceEpoch() - end) > 60) return false;
    auto previous = start - 1;
    for (const auto &value : points) {
        const auto point = value.toArray();
        if (point.size() != 2) return false;
        const auto at = point[0].toInteger();
        const auto used = point[1].toDouble(-1);
        if (at <= previous || at >= end || used < 0 || used > 100) return false;
        previous = at;
    }
    const auto forecast = history["run_out_at"];
    return forecast.isNull() || forecast.isUndefined()
        || (forecast.toInteger() > previous && forecast.toInteger() < end);
}
}

bool Usage::parse(const QByteArray &json, QVariantList &providers) {
    QJsonParseError error;
    const auto doc = QJsonDocument::fromJson(json, &error);
    if (error.error != QJsonParseError::NoError || !doc.isArray() || doc.array().size() > 64) return false;
    QVariantList result;
    QSet<QString> names;
    for (const auto &value : doc.array()) {
        if (!value.isObject()) return false;
        auto p = value.toObject();
        const auto name = p["provider_name"].toString().trimmed();
        if (name.isEmpty() || names.contains(name.toLower()) || !p.contains("error")
            || (!p["error"].isNull() && !p["error"].isString())
            || !p["is_success"].isBool() || p["is_success"].toBool() != p["error"].isNull()
            || !p["needs_reauth"].isBool()) return false;
        names.insert(name.toLower());
        // Additive presence metadata. Older servers omit it, and any value other
        // than the exact string "absent" stays visible: never hide the unknown.
        const auto presence = p.value("account_presence");
        p["account_presence"] = presence.isString() && presence.toString() == QStringLiteral("absent")
            ? QStringLiteral("absent") : QStringLiteral("present");
        const auto type = p["provider_type"];
        if (!type.isString() || type.toString().isEmpty() || type.toString().toUcs4().size() > 32)
            p["provider_type"] = name;
        QJsonValue account(QJsonValue::Null);
        if (p["account"].isObject()) {
            auto candidate = p["account"].toObject();
            const auto id = candidate["id"];
            const auto label = candidate["label"].toString().trimmed();
            const auto points = label.toUcs4();
            static const QRegularExpression idPattern(QStringLiteral("\\A[a-z0-9][a-z0-9_-]{0,31}\\z"));
            if (id.isString() && id.toString().size() <= 32 && idPattern.match(id.toString()).hasMatch()
                && !points.isEmpty() && points.size() <= 32
                && std::none_of(points.cbegin(), points.cend(), [](char32_t point) {
                    return QChar::category(point) == QChar::Other_Control;
                })) {
                candidate["label"] = label;
                account = candidate;
            }
        }
        p["account"] = account;
        QJsonValue resetCredits(QJsonValue::Null);
        if (p["error"].isNull() && p["rate_limit_reset_credits"].isObject()) {
            const auto credits = p["rate_limit_reset_credits"].toObject();
            const auto countValue = credits["available_count"];
            const double count = countValue.toDouble(-1);
            constexpr double maxSafeInteger = 9007199254740991.0;
            if (countValue.isDouble() && std::isfinite(count) && count >= 0
                && count <= maxSafeInteger && std::floor(count) == count) {
                const QString fingerprint = credits["account_fingerprint"].toString();
                static const QRegularExpression fingerprintPattern(QStringLiteral("^[0-9a-f]{64}$"));
                QJsonObject normalized{{"available_count", count},
                    {"account_fingerprint", fingerprint.size() == 64 && fingerprintPattern.match(fingerprint).hasMatch()
                        ? QJsonValue(fingerprint) : QJsonValue(QJsonValue::Null)},
                    {"usable_now", credits["usable_now"].isBool() ? credits["usable_now"] : QJsonValue(QJsonValue::Null)},
                    {"kinds", normalizeResetKinds(credits["kinds"])}};
                // Evidence is an optional, bounded list of canonical request
                // UUIDs. A malformed list cannot retire any local receipt.
                const auto evidence = credits["reconciled_request_ids"];
                if (evidence.isArray() && evidence.toArray().size() <= 1024) {
                    QSet<QString> seen;
                    bool valid = true;
                    for (const auto &id : evidence.toArray()) {
                        const QString text = id.toString();
                        const QUuid uuid(text);
                        if (!id.isString() || uuid.isNull() || text != uuid.toString(QUuid::WithoutBraces) || seen.contains(text)) {
                            valid = false;
                            break;
                        }
                        seen.insert(text);
                    }
                    if (valid) normalized["reconciled_request_ids"] = evidence;
                }
                resetCredits = normalized;
            }
        }
        p["rate_limit_reset_credits"] = resetCredits;
        p["reset_automation"] = normalizeResetAutomation(p["reset_automation"]);
        p["usage_details"] = p["error"].isNull() ? normalizeDetails(p["usage_details"]) : QJsonValue(QJsonValue::Null);
        // Optional per-entry fetch metadata. Older servers omit it; anything
        // malformed or inconsistent with the frozen error contract is dropped
        // so it can never enable a stale reading for that entry.
        QJsonValue fetchStatus(QJsonValue::Null);
        if (p["fetch_status"].isObject()) {
            const auto status = p["fetch_status"].toObject();
            const auto fetchedAt = status["fetched_at"];
            const auto kind = status["failure_kind"];
            const auto epoch = status["credential_epoch"];
            static const QStringList kinds{"transient", "rate_limited", "auth", "other"};
            const bool validTime = fetchedAt.isString() && fetchedAt.toString().size() <= 64
                && QDateTime::fromString(fetchedAt.toString(), Qt::ISODateWithMs).isValid();
            const bool validKind = kind.isNull() || kind.isUndefined() ? p["error"].isNull()
                : kind.isString() && kinds.contains(kind.toString()) && !p["error"].isNull();
            const bool validEpoch = epoch.isNull() || epoch.isUndefined()
                || (epoch.isString() && !epoch.toString().isEmpty() && epoch.toString().size() <= 256);
            if (validTime && validKind && validEpoch) {
                QJsonObject normalized{{"fetched_at", fetchedAt},
                    {"failure_kind", kind.isString() ? kind : QJsonValue(QJsonValue::Null)},
                    {"credential_epoch", epoch.isString() ? epoch : QJsonValue(QJsonValue::Null)}};
                const auto diagnostics = normalizeFetchDiagnostics(status["diagnostics"]);
                if (!diagnostics.isEmpty()) normalized["diagnostics"] = diagnostics;
                fetchStatus = normalized;
            }
        }
        p["fetch_status"] = fetchStatus;
        const auto events = p.value("usage_events");
        if ((!events.isArray() && !events.isNull()) || events.toArray().size() > 24)
            p.remove("usage_events");
        QJsonArray buckets;
        if (p["error"].isNull()) {
            if (p.contains("buckets") && !p["buckets"].isArray()) return false;
            buckets = p.value("buckets").toArray();
            // An explicit empty list means no meters; only older servers
            // that omit the bucket contract need the legacy header fallback.
            if (!p.contains("buckets")) {
                if (!p["current"].isObject() || !p["show_secondary"].isBool()) return false;
                auto primary = p["current"].toObject();
                primary["id"] = "session"; primary["label"] = p["primary_label"];
                primary["status_text"] = p["primary_status_text"];
                buckets.append(primary);
                if (p["show_secondary"].toBool()) {
                    auto weekly = p["weekly"].toObject();
                    weekly["id"] = "weekly"; weekly["label"] = p["secondary_label"];
                    weekly["status_text"] = p["secondary_status_text"];
                    buckets.append(weekly);
                }
            }
        }
        if (buckets.size() > 12) return false;
        QSet<QString> ids;
        for (const auto &item : buckets) {
            if (!item.isObject()) return false;
            const auto b = item.toObject();
            const double utilization = b["utilization"].toDouble(-1);
            const QString id = b["id"].toString();
            if (id.isEmpty() || ids.contains(id) || b["label"].toString().trimmed().isEmpty()
                || !b["utilization"].isDouble() || !std::isfinite(utilization) || utilization < 0 || utilization > 100) return false;
            if (!b["resets_at"].isNull() && !b["resets_at"].isUndefined()
                && (!b["resets_at"].isString() || !QDateTime::fromString(b["resets_at"].toString(), Qt::ISODateWithMs).isValid())) return false;
            if (!b["status_text"].isUndefined() && !b["status_text"].isNull() && !b["status_text"].isString()) return false;
            ids.insert(id);
        }
        // Match Windows' presentation fallback for older API responses. Auto
        // keeps its countdown; Other Models uses the primary billing status.
        for (int i = 0; i < buckets.size(); ++i) {
            auto b = buckets[i].toObject();
            if (b["status_text"].toString().trimmed().isEmpty()) {
                const auto id = b["id"].toString().toLower();
                if ((id == "api" || (i == 0 && id != "auto")) && !p["primary_status_text"].toString().trimmed().isEmpty())
                    b["status_text"] = p["primary_status_text"];
                else if ((id == "weekly" || id == "on_demand") && !p["secondary_status_text"].toString().trimmed().isEmpty())
                    b["status_text"] = p["secondary_status_text"];
            }
            // Optional metadata never invalidates an otherwise usable snapshot.
            const auto start = QDateTime::fromString(b["starts_at"].toString(), Qt::ISODateWithMs);
            const auto end = QDateTime::fromString(b["resets_at"].toString(), Qt::ISODateWithMs);
            const auto span = start.secsTo(end);
            if (!start.isValid() || !end.isValid() || span <= 0 || span > 366LL * 86400)
                b["starts_at"] = QJsonValue::Null;
            if (!b["detail_text"].isString() || b["detail_text"].toString().size() > 4096)
                b["detail_text"] = QJsonValue::Null;
            if (!b["measurement"].isNull() && !b["measurement"].isUndefined()
                && b["measurement"] != "percent" && b["measurement"] != "status")
                b["measurement"] = "unknown";
            const int level = b["warning_level"].toInt(-1);
            if (level < 0 || level > 3) b.remove("warning_level");
            if (!validHistory(b)) b.remove("history");
            buckets[i] = b;
        }
        p["buckets"] = buckets;
        p["provider_name"] = name;
        p["display_name"] = displayName(name);
        result.append(p.toVariantMap());
    }
    const QStringList order {"claude", "codex", "cursor", "grok", "opencodego", "musecode", "antigravity", "muse"};
    std::stable_sort(result.begin(), result.end(), [&](const QVariant &a, const QVariant &b) {
        auto rank = [&](const QVariant &v) {
            const auto row = v.toMap();
            const auto i = order.indexOf(providerType(row).toLower());
            return (i < 0 ? 99 : i) * 2 + (row["account"].isNull() ? 0 : 1);
        };
        return rank(a) < rank(b);
    });
    providers = result;
    return true;
}

QString Usage::remainingText(qint64 seconds) {
    const qint64 minutes = (seconds + 59) / 60;
    if (minutes >= 1440) return QString("%1d %2h").arg(minutes / 1440).arg((minutes % 1440) / 60);
    if (minutes >= 60) return QString("%1h %2m").arg(minutes / 60).arg(minutes % 60);
    return QString("%1m").arg(minutes);
}

QString Usage::countdown(const QString &timestamp) {
    const auto when = QDateTime::fromString(timestamp, Qt::ISODateWithMs);
    if (!when.isValid()) return "No scheduled reset";
    const auto seconds = QDateTime::currentDateTimeUtc().secsTo(when);
    if (seconds <= 0) return "Reset pending";
    return "Resets in " + remainingText(seconds);
}

QString Usage::resetTimeLabel(const QString &timestamp, const QDateTime &now, const QLocale &locale) {
    const auto when = QDateTime::fromString(timestamp, Qt::ISODateWithMs);
    if (!when.isValid() || !now.isValid()) return {};
    const auto local = when.toTimeZone(now.timeZone());
    const auto date = local.date();
    const auto days = now.date().daysTo(date);
    QString day;
    if (days == 0) day = QStringLiteral("Today");
    else if (days == 1) day = QStringLiteral("Tomorrow");
    // Count local calendar dates, not elapsed 24-hour periods. Next Monday
    // must show a date on Monday even when it is only 6 days and 5 hours away.
    else if (days > 1 && days < 7) day = locale.dayName(date.dayOfWeek(), QLocale::LongFormat);
    else day = locale.toString(date, date.year() == now.date().year()
        ? QStringLiteral("ddd, MMM d") : QStringLiteral("ddd, MMM d, yyyy"));
    return QStringLiteral("%1 at %2").arg(day, locale.toString(local.time(), QLocale::ShortFormat));
}

QVariantMap Usage::period(const QString &provider, const QVariantMap &bucket) {
    const QString name = provider.toLower(), id = bucket["id"].toString().toLower();
    const bool knownProvider = QStringList{"claude", "codex", "cursor", "grok", "opencodego", "musecode", "antigravity", "muse"}.contains(name);
    qint64 duration = 0, step = 0;
    QString window, unit;
    if (knownProvider && (id == "weekly" || id.startsWith("weekly_"))) {
        duration = 7 * 86400; step = 86400; window = "7-day window"; unit = "Day";
    } else if ((QStringList{"claude", "codex", "opencodego", "musecode", "antigravity"}.contains(name) && id == "session")
        || (name == "antigravity" && id.startsWith("session_"))) {
        const bool weeklyFallback = bucket["label"].toString().contains("weekly", Qt::CaseInsensitive);
        duration = weeklyFallback ? 7 * 86400 : 5 * 3600;
        step = weeklyFallback ? 86400 : 3600;
        window = weeklyFallback ? "7-day window" : "5-hour window";
        unit = weeklyFallback ? "Day" : "Hour";
    } else if (name == "cursor" && QStringList{"session", "plan", "auto", "api", "on_demand"}.contains(id)) {
        duration = 30 * 86400; step = 7 * 86400; window = "30-day billing estimate"; unit = "Week";
    } else if ((name == "grok" && QStringList{"session", "credits", "plan", "on_demand"}.contains(id))
        || (name == "opencodego" && id == "monthly")) {
        const auto reset = QDateTime::fromString(bucket["resets_at"].toString(), Qt::ISODateWithMs).toUTC();
        if (reset.isValid()) duration = reset.addMonths(-1).secsTo(reset);
        step = 7 * 86400; window = name == "opencodego" ? "calendar-month window" : "calendar-month billing estimate"; unit = "Week";
    }
    const auto start = QDateTime::fromString(bucket["starts_at"].toString(), Qt::ISODateWithMs).toUTC();
    const auto end = QDateTime::fromString(bucket["resets_at"].toString(), Qt::ISODateWithMs).toUTC();
    const qint64 reportedDuration = start.secsTo(end);
    if (start.isValid() && end.isValid() && reportedDuration > 0 && reportedDuration <= 366LL * 86400) {
        duration = reportedDuration;
        step = duration > 14 * 86400 ? 7 * 86400 : duration > 86400 ? 86400 : 3600;
        unit = step == 7 * 86400 ? "Week" : step == 86400 ? "Day" : "Hour";
        window = "provider-reported usage window";
    }
    return {{"seconds", duration}, {"step", step}, {"unit", unit}, {"label", window}};
}

QVariantList Usage::notches(const QString &provider, const QVariantMap &bucket) {
    if (!isPercent(bucket)) return {};
    const auto window = period(provider, bucket);
    const auto duration = window["seconds"].toLongLong(), step = window["step"].toLongLong();
    QVariantList result;
    if (duration <= 0 || step <= 0) return result;
    for (qint64 elapsed = step; elapsed < duration; elapsed += step) {
        const auto label = QString("%1 %2").arg(window["unit"].toString()).arg(elapsed / step);
        result.append(QVariantMap{{"fraction", double(elapsed) / duration},
            {"label", label + (window["unit"] == "Week" ? QString(" · day %1").arg(elapsed / 86400) : QString())}});
    }
    return result;
}

QVariantMap Usage::pacing(const QString &provider, const QVariantMap &bucket, const QDateTime &now) {
    auto unavailable = [](const QString &reason) {
        return QVariantMap{{"available", false}, {"label", "Pace unavailable"}, {"detail", reason}, {"remainingDetail", reason}};
    };
    if (!isPercent(bucket)) return unavailable("This row does not report a measured usage percentage.");
    const auto reset = QDateTime::fromString(bucket["resets_at"].toString(), Qt::ISODateWithMs).toUTC();
    if (!reset.isValid()) return unavailable("This meter has no reset time, so its pacing cannot be estimated.");
    if (reset <= now) return unavailable("The reset time has passed. Waiting for the backend's next usage window.");
    const auto periodInfo = period(provider, bucket);
    const auto duration = periodInfo["seconds"].toLongLong();
    const auto window = periodInfo["label"].toString();
    if (duration <= 0) return unavailable("This meter has no known usage-window length. A reset time alone cannot establish pacing.");
    const auto remaining = now.secsTo(reset);
    if (remaining > duration) return unavailable("The reset is outside the expected usage window; no pacing estimate is shown.");
    const double expected = 100.0 * (duration - remaining) / duration;
    const double used = bucket["utilization"].toDouble();
    const double difference = used - expected;
    const qint64 seconds = qRound64(difference * duration / 100.0);
    const bool onPace = std::abs(seconds) < 60;
    const qint64 minutes = (std::abs(seconds) + 30) / 60;
    QString offset;
    if (minutes >= 1440) {
        offset = QString("%1d").arg(minutes / 1440);
        if ((minutes % 1440) / 60) offset += QString(" %1h").arg((minutes % 1440) / 60);
    } else if (minutes >= 60) {
        offset = QString("%1h").arg(minutes / 60);
        if (minutes % 60) offset += QString(" %1m").arg(minutes % 60);
    } else offset = QString("%1m").arg(minutes);
    const QString label = onPace ? "On pace" : QString("%1 %2 pace").arg(offset, difference > 0 ? "ahead of" : "behind");
    const QString explanation = onPace ? "Your usage is within one minute of steady spending."
        : difference > 0 ? QString("You've used the allowance scheduled for %1 from now.").arg(offset)
                        : QString("You have %1 of steady-spending allowance in reserve.").arg(offset);
    const auto describe = [&](const QString &summary, double actual, double planned) {
        return QString(summary + " · %3 pp %4 pace.\n%5\nThe marker estimates steady spending across a %6.\nThis compares usage with elapsed time; it does not predict when you'll run out.")
            .arg(actual, 0, 'f', 1).arg(planned, 0, 'f', 1).arg(std::abs(difference), 0, 'f', 1)
            .arg(onPace ? "from" : difference >= 0 ? "over" : "under").arg(explanation, window);
    };
    const QString detail = describe("%1% used · %2% expected by now", used, expected);
    const QString remainingDetail = describe("%1% left · %2% expected left by now", qMax(0.0, 100 - used), 100 - expected);
    return {{"available", true}, {"expected", expected}, {"difference", difference},
        {"onPace", onPace}, {"over", !onPace && difference > 0}, {"label", label}, {"detail", detail}, {"remainingDetail", remainingDetail}};
}

QVariantMap Usage::concern(const QString &provider, const QVariantMap &bucket, const QDateTime &now) {
    if (!isPercent(bucket)) return {{"severity", 0}, {"color", warningColor(WarningLevel::Normal)},
        {"level", warningName(WarningLevel::Normal)}, {"pressure", 0}, {"available", false},
        {"detail", "This row does not report a measured usage percentage."},
        {"remainingDetail", "This row does not report a measured usage percentage."}};
    const auto pace = pacing(provider, bucket, now);
    const double used = qBound(0.0, bucket["utilization"].toDouble(), 100.0);
    const double remaining = 100.0 - used;
    const bool available = pace["available"].toBool();
    double pressure = 0;
    QString explanation;
    if (available) {
        const double timeRemaining = 100.0 - pace["expected"].toDouble();
        // Fraction of the allowance for the remaining time already spent early.
        // Divide by remaining time, not elapsed time: small early bursts stay calm.
        pressure = qBound(0.0, (timeRemaining - remaining) / qMax(0.000001, timeRemaining), 1.0);
        explanation = QString("%1% allowance left · %2% of the window left.\n%3% of the expected remaining allowance has been spent ahead of schedule.")
            .arg(remaining, 0, 'f', 1).arg(timeRemaining, 0, 'f', 1).arg(pressure * 100, 0, 'f', 1);
        if (used >= 95)
            explanation += used >= 100 ? "\nThe allowance is exhausted." : "\nVery little allowance remains, even if usage is on pace.";
        explanation += "\nPacing concern: yellow at 10%, orange at 25%, red at 50% of remaining allowance spent early.";
    } else {
        // Retain the original Windows percentage fallback only without timing.
        explanation = "Window timing is unavailable. Color uses usage alone: yellow at 50%, orange at 75%, red at 90%.";
    }
    const auto level = warningLevel(used, available, pressure);
    return {{"severity", int(level)}, {"color", warningColor(level)}, {"level", warningName(level)}, {"pressure", pressure}, {"available", available},
        {"remaining", remaining}, {"detail", pace["detail"].toString() + "\n\n" + explanation},
        {"remainingDetail", pace["remainingDetail"].toString() + "\n\n" + explanation}};
}
