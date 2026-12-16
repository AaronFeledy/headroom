#include "usagedetails.h"
#include "usage.h"
#include <QJsonArray>
#include <QJsonObject>
#include <QRegularExpression>
#include <cmath>

namespace {
const QJsonValue nullValue(QJsonValue::Null);
QJsonValue label(const QJsonValue &v) {
    if (!v.isString()) return nullValue;
    const QString s = v.toString().trimmed();
    // Display labels only: never render markup, addresses, URLs or identifiers.
    static const QRegularExpression unsafe(QStringLiteral("[<>@:/\\\\\\x{0000}-\\x{001f}\\x{007f}-\\x{009f}\\x{202a}-\\x{202e}\\x{2066}-\\x{2069}]|[0-9a-fA-F]{32}"));
    return s.isEmpty() || s.size() > 80 || unsafe.match(s).hasMatch() ? nullValue : QJsonValue(s);
}
QJsonValue timeValue(const QJsonValue &v) {
    if (!v.isString() || v.toString().size() > 64) return nullValue;
    static const QRegularExpression zone(QStringLiteral("(Z|[+-][0-9]{2}:[0-9]{2})$"));
    const auto t = QDateTime::fromString(v.toString(), Qt::ISODateWithMs);
    return !t.isValid() || t.date().year() < 1970 || t.date().year() > 9999
        || !zone.match(v.toString()).hasMatch() ? nullValue : QJsonValue(t.toUTC().toString(Qt::ISODateWithMs));
}
QJsonValue integer(const QJsonValue &v) {
    const double n = v.toDouble(-1);
    return !v.isDouble() || !std::isfinite(n) || n < 0 || n > 9007199254740991.0 || std::floor(n) != n
        ? nullValue : v;
}
QJsonValue detailText(const QJsonValue &v) {
    if (!v.isString()) return nullValue;
    const QString s = v.toString().trimmed();
    static const QRegularExpression unsafe(QStringLiteral("[<>@:/\\\\\\x{0000}-\\x{001f}\\x{007f}-\\x{009f}\\x{202a}-\\x{202e}\\x{2066}-\\x{2069}]|[0-9a-fA-F]{32}"));
    return s.isEmpty() || s.size() > 160 || unsafe.match(s).hasMatch() ? nullValue : QJsonValue(s);
}
QJsonValue nonNegativeNumber(const QJsonValue &v) {
    const double n = v.toDouble(-1);
    return !v.isDouble() || !std::isfinite(n) || n < 0 || n > 9007199254740991.0 ? nullValue : v;
}
QJsonValue unitToken(const QJsonValue &v) {
    if (!v.isString()) return nullValue;
    const QString s = v.toString().trimmed();
    static const QRegularExpression valid(QStringLiteral("^[a-z0-9_]{1,32}$"));
    return valid.match(s).hasMatch() ? QJsonValue(s) : nullValue;
}
QString addCommas(const QString &digits) {
    if (digits.size() <= 3) return digits;
    QString out;
    out.reserve(digits.size() + (digits.size() - 1) / 3);
    int rem = digits.size() % 3;
    if (rem == 0) rem = 3;
    out.append(digits.left(rem));
    for (int i = rem; i < digits.size(); i += 3) {
        out.append(QLatin1Char(','));
        out.append(digits.mid(i, 3));
    }
    return out;
}
QString unitDisplayLabel(const QString &unit, const QString &labelText) {
    if (unit == QStringLiteral("ai_credits")) return QStringLiteral("AI credits");
    if (unit == QStringLiteral("credits")) return QStringLiteral("credits");
    if (!labelText.isEmpty()) return labelText.toLower();
    return QStringLiteral("credits");
}
QJsonValue boolean(const QJsonValue &v) { return v.isBool() ? v : nullValue; }
QJsonValue scope(const QJsonValue &v) {
    if (!v.isObject()) return nullValue;
    const auto o = v.toObject();
    const QString kind = o["kind"].toString();
    return QJsonObject{{"kind", QStringList{"personal", "team"}.contains(kind) ? kind : QStringLiteral("unknown")},
        {"shared_pool", boolean(o["shared_pool"])}};
}
QJsonObject observation(const QJsonValue &v) {
    if (!v.isObject()) return {};
    const auto o = v.toObject();
    const QString state = o["state"].toString();
    if (!QStringList{"ok", "stale", "unknown", "unsupported"}.contains(state)) return {};
    return {{"state", state}, {"observed_at", timeValue(o["observed_at"])}};
}
template <typename Decode> QJsonValue list(const QJsonValue &v, Decode decode) {
    if (!v.isArray() || v.toArray().size() > 64) return nullValue;
    QJsonArray result;
    for (const auto &item : v.toArray()) {
        if (!item.isObject()) continue;
        const auto row = decode(item.toObject());
        if (!row.isEmpty()) result.append(row);
    }
    return result;
}
QString scopeText(const QVariantMap &row) {
    const auto s = row["scope"].toMap();
    if (s["kind"] == "personal") return QStringLiteral("Personal");
    if (s["kind"] != "team") return {};
    if (s["shared_pool"].isNull()) return QStringLiteral("Team");
    return s["shared_pool"].toBool() ? QStringLiteral("Team shared pool") : QStringLiteral("Team · separate allowance");
}
bool known(const QVariantMap &s) { return s["state"] == "ok" || s["state"] == "stale"; }
QString money(const QVariant &v) {
    if (v.isNull()) return QStringLiteral("unknown");
    const qint64 n = v.toLongLong();
    return QStringLiteral("$%1.%2 USD").arg(n / 100).arg(n % 100, 2, 10, QLatin1Char('0'));
}
QString date(const QVariant &v) { return Usage::resetTimeLabel(v.toString()); }
}

QJsonValue Usage::normalizeDetails(const QJsonValue &value) {
    if (!value.isObject()) return nullValue;
    const auto input = value.toObject();
    QJsonObject out;
    auto plan = observation(input["plan"]);
    if (!plan.isEmpty()) {
        const auto p = input["plan"].toObject();
        plan["label"] = label(p["label"]); plan["is_unlimited"] = boolean(p["is_unlimited"]); plan["scope"] = scope(p["scope"]);
    }
    out["plan"] = plan.isEmpty() ? nullValue : QJsonValue(plan);
    out["quotas"] = list(input["quotas"], [](const QJsonObject &q) {
        auto row = observation(q);
        static const QRegularExpression id(QStringLiteral("^[a-z][a-z0-9_]{0,79}$"));
        if (row.isEmpty() || !id.match(q["bucket_id"].toString()).hasMatch()) return QJsonObject{};
        row["bucket_id"] = q["bucket_id"]; row["plan_label"] = label(q["plan_label"]);
        row["has_available_usage"] = boolean(q["has_available_usage"]); row["scope"] = scope(q["scope"]);
        return row;
    });
    for (const auto &key : {"finances", "credit_grants", "reset_inventory", "product_usage"}) {
        const auto raw = input[key].toObject();
        auto section = observation(input[key]);
        if (section.isEmpty()) { out[key] = nullValue; continue; }
        const QString name = QLatin1String(key);
        if (name == "finances") section["items"] = list(raw["items"], [](const QJsonObject &r) {
            if (r["currency"] != "USD") return QJsonObject{};
            QJsonObject o{{"currency", "USD"}, {"scope", scope(r["scope"])}, {"starts_at", timeValue(r["starts_at"])}, {"resets_at", timeValue(r["resets_at"])}};
            for (const auto &k : {"included_used_minor", "included_limit_minor", "included_remaining_minor", "prepaid_remaining_minor", "extra_used_minor", "extra_cap_minor"}) o[k] = integer(r[k]);
            o["extra_enabled"] = boolean(r["extra_enabled"]); o["auto_top_up_enabled"] = boolean(r["auto_top_up_enabled"]);
            return o;
        });
        if (name == "credit_grants") section["items"] = list(raw["items"], [](const QJsonObject &r) {
            if (r["currency"] != "USD") return QJsonObject{};
            return QJsonObject{{"currency", "USD"}, {"display_name", label(r["display_name"])}, {"product", label(r["product"])},
                {"remaining_minor", integer(r["remaining_minor"])}, {"total_minor", integer(r["total_minor"])},
                {"expires_at", timeValue(r["expires_at"])}, {"scope", scope(r["scope"])}};
        });
        if (name == "reset_inventory") {
            section["reported_count"] = integer(raw["reported_count"]); section["valid_now_count"] = integer(raw["valid_now_count"]);
            section["windows"] = list(raw["windows"], [](const QJsonObject &r) {
                const auto count = integer(r["count"]);
                if (count.isNull()) return QJsonObject{};
                return QJsonObject{{"count", count}, {"valid_from", timeValue(r["valid_from"])}, {"expires_at", timeValue(r["expires_at"])}};
            });
        }
        if (name == "product_usage") {
            section["parent_bucket_id"] = label(raw["parent_bucket_id"]);
            section["items"] = list(raw["items"], [](const QJsonObject &r) {
                const auto product = label(r["product"]); const double n = r["reported_percent"].toDouble(-1);
                if (product.isNull() || !r["reported_percent"].isDouble() || !std::isfinite(n) || n < 0 || n > 100) return QJsonObject{};
                return QJsonObject{{"product", product}, {"reported_percent", n}};
            });
        }
        out[key] = section;
    }
    if (input.contains(QStringLiteral("credits"))) {
        const auto raw = input["credits"].toObject();
        auto section = observation(input["credits"]);
        if (section.isEmpty()) {
            out["credits"] = nullValue;
        } else {
            const auto unit = unitToken(raw["unit"]);
            section["unit"] = unit.isNull() ? QJsonValue(QStringLiteral("credits")) : unit;
            section["label"] = label(raw["label"]);
            section["remaining"] = nonNegativeNumber(raw["remaining"]);
            section["unlimited"] = boolean(raw["unlimited"]);
            section["limit_reached"] = boolean(raw["limit_reached"]);
            section["detail_text"] = detailText(raw["detail_text"]);
            out["credits"] = section;
        }
    }
    return out;
}

QStringList Usage::detailRows(const QVariantMap &provider, const QDateTime &now) {
    QStringList rows;
    if (!provider["error"].isNull() || !provider["is_success"].toBool()) return rows;
    const auto details = provider["usage_details"].toMap();
    auto add = [&](const QVariantMap &section, const QString &text, const QVariantMap &row = QVariantMap{}) {
        if (text.isEmpty() || !known(section)) return;
        QString result = text;
        const auto context = scopeText(row);
        if (!context.isEmpty()) result += " · " + context;
        if (section["state"] == "stale") result = "Previously reported: " + result;
        const auto observed = date(section["observed_at"]);
        if (!observed.isEmpty()) result += " · Observed " + observed;
        rows.append(result);
    };
    const auto plan = details["plan"].toMap();
    QStringList planFacts;
    if (!plan["label"].toString().isEmpty() && plan["label"].toString() != provider["subtitle"].toString()) planFacts << plan["label"].toString();
    if (!plan["is_unlimited"].isNull()) planFacts << (plan["is_unlimited"].toBool() ? "Unlimited plan reported" : "Limited plan reported");
    if (!planFacts.isEmpty() || !scopeText(plan).isEmpty()) add(plan, planFacts.isEmpty() ? "Plan" : planFacts.join(" · "), plan);
    for (const auto &v : details["quotas"].toList()) {
        const auto q = v.toMap(); const QString id = q["bucket_id"].toString();
        const bool sand = id == "weekly_grok_bot" && Usage::providerType(provider) == "Cursor";
        QVariantMap bucket;
        for (const auto &b : provider["buckets"].toList()) if (b.toMap()["id"] == id) bucket = b.toMap();
        if (bucket.isEmpty() && !sand) continue;
        QStringList facts;
        if (!q["plan_label"].toString().isEmpty()) facts << q["plan_label"].toString();
        // Sand's availability is meaningful only on its real Cursor meter. True
        // is not evidence of a purchased allowance or shared standalone account.
        if (sand && !q["has_available_usage"].isNull())
            facts << (q["state"] == "stale" ? (q["has_available_usage"].toBool() ? "Availability was reported" : "No available usage was reported")
                : q["has_available_usage"].toBool() ? "Usage available (not proof of paid access)" : "No usage available");
        if (!facts.isEmpty() || !scopeText(q).isEmpty()) add(q, (bucket.isEmpty() ? QStringLiteral("Grok Bot") : bucket["label"].toString()) + ": " + facts.join(" · "), q);
    }
    const auto finances = details["finances"].toMap();
    for (const auto &v : finances["items"].toList()) {
        const auto r = v.toMap(); QStringList facts;
        bool meaningful = r["extra_enabled"].toBool() || r["auto_top_up_enabled"].toBool();
        for (const auto &k : {"included_used_minor", "included_limit_minor", "included_remaining_minor", "prepaid_remaining_minor", "extra_used_minor", "extra_cap_minor"}) meaningful |= r[k].toLongLong() > 0;
        if (!meaningful) continue;
        if (!r["prepaid_remaining_minor"].isNull()) facts << "Prepaid balance " + money(r["prepaid_remaining_minor"]);
        if (!r["included_used_minor"].isNull() || !r["included_limit_minor"].isNull()) facts << "Included spend " + money(r["included_used_minor"]) + " / " + money(r["included_limit_minor"]) + " cap";
        if (!r["included_remaining_minor"].isNull()) facts << "Included balance " + money(r["included_remaining_minor"]);
        if (!r["extra_used_minor"].isNull() || !r["extra_cap_minor"].isNull()) facts << "Extra spend " + money(r["extra_used_minor"]) + " / " + money(r["extra_cap_minor"]) + " cap";
        if (!r["extra_enabled"].isNull()) facts << (r["extra_enabled"].toBool() ? "Extra usage enabled" : "Extra usage disabled");
        if (!r["auto_top_up_enabled"].isNull()) facts << (r["auto_top_up_enabled"].toBool() ? "Auto top-up enabled" : "Auto top-up disabled");
        if (!date(r["starts_at"]).isEmpty()) facts << "Period starts " + date(r["starts_at"]);
        if (!date(r["resets_at"]).isEmpty()) facts << "Period ends " + date(r["resets_at"]);
        add(finances, facts.join(" · "), r);
    }
    const auto credits = details["credits"].toMap();
    if (known(credits)) {
        const bool unlimited = credits["unlimited"].toBool();
        const bool hasRemaining = !credits["remaining"].isNull();
        const double remaining = hasRemaining ? credits["remaining"].toDouble() : 0.0;
        if (unlimited || (hasRemaining && remaining > 0.0)) {
            const QString heading = credits["label"].toString().isEmpty() ? QStringLiteral("Credits") : credits["label"].toString();
            QStringList facts;
            facts << (unlimited ? heading + QStringLiteral(": Unlimited")
                                : heading + QStringLiteral(": ") + Usage::formatCreditNumber(remaining) + QStringLiteral(" remaining"));
            if (credits["limit_reached"].toBool()) facts << QStringLiteral("Overage limit reached");
            const QString extra = credits["detail_text"].toString();
            if (!extra.isEmpty()) facts << extra;
            add(credits, facts.join(QStringLiteral(" · ")));
        }
    }
    const auto grants = details["credit_grants"].toMap();
    for (const auto &v : grants["items"].toList()) {
        const auto r = v.toMap();
        if (r["remaining_minor"].toLongLong() <= 0 && r["total_minor"].toLongLong() <= 0) continue;
        QString text = "Restricted grant: " + (r["display_name"].toString().isEmpty() ? QStringLiteral("Unnamed grant") : r["display_name"].toString());
        if (!r["product"].isNull()) text += " · Product " + r["product"].toString();
        const auto expiry = QDateTime::fromString(r["expires_at"].toString(), Qt::ISODateWithMs);
        text += expiry.isValid() && expiry <= now ? " · Expired · Reported balance " : " · Reported balance ";
        text += money(r["remaining_minor"]);
        if (!r["total_minor"].isNull()) text += " / " + money(r["total_minor"]) + " granted";
        if (expiry.isValid()) text += " · Expiry " + date(r["expires_at"]);
        add(grants, text, r);
    }
    const auto inventory = details["reset_inventory"].toMap();
    if (Usage::providerType(provider).compare("Grok", Qt::CaseInsensitive) == 0) {
        QStringList facts;
        if (inventory["reported_count"].toLongLong() > 0) facts << inventory["reported_count"].toString() + " reported";
        if (inventory["state"] == "ok" && !inventory["valid_now_count"].isNull()
            && (inventory["reported_count"].toLongLong() > 0 || inventory["valid_now_count"].toLongLong() > 0))
            facts << inventory["valid_now_count"].toString() + " in valid windows at observation";
        if (!facts.isEmpty()) add(inventory, "Reset inventory (read-only): " + facts.join(" · "));
        for (const auto &v : inventory["windows"].toList()) {
            const auto r = v.toMap(); if (r["count"].toLongLong() <= 0) continue;
            QString text = "Reset window: " + r["count"].toString() + " reported";
            if (!date(r["valid_from"]).isEmpty()) text += " · From " + date(r["valid_from"]);
            const auto expiry = QDateTime::fromString(r["expires_at"].toString(), Qt::ISODateWithMs);
            if (expiry.isValid()) text += (expiry <= now ? " · Expired " : " · Expires ") + date(r["expires_at"]);
            add(inventory, text);
        }
    }
    const auto products = details["product_usage"].toMap();
    for (const auto &v : products["items"].toList()) {
        const auto r = v.toMap();
        add(products, "Reported contribution: " + r["product"].toString() + " · "
            + QString::number(r["reported_percent"].toDouble(), 'g', 6) + "% (not a quota)");
    }
    return rows;
}

QString Usage::formatCreditNumber(double value) {
    if (!std::isfinite(value)) return QStringLiteral("0");
    const double absVal = std::abs(value);
    const double rounded = std::round(absVal * 100.0) / 100.0;
    if (rounded == 0.0) return QStringLiteral("0");
    QString raw = QString::number(rounded, 'f', 2);
    while (raw.endsWith(QLatin1Char('0'))) raw.chop(1);
    if (raw.endsWith(QLatin1Char('.'))) raw.chop(1);
    const int dot = raw.indexOf(QLatin1Char('.'));
    if (dot < 0) return addCommas(raw);
    return addCommas(raw.left(dot)) + raw.mid(dot);
}

QString Usage::formatUsdMinor(qint64 cents) {
    const qint64 absCents = cents < 0 ? -cents : cents;
    const QString whole = addCommas(QString::number(absCents / 100));
    return QStringLiteral("$%1.%2").arg(whole).arg(absCents % 100, 2, 10, QLatin1Char('0'));
}

QString Usage::formatCreditDelta(double delta, const QString &kind) {
    if (!std::isfinite(delta)) return {};
    const QString sign = delta > 0 ? QStringLiteral("+") : QStringLiteral("\u2212");
    if (kind == QStringLiteral("usd")) {
        const qint64 cents = std::llround(std::abs(delta));
        if (cents <= 0) return {};
        return sign + formatUsdMinor(cents);
    }
    const double rounded = std::round(std::abs(delta) * 100.0) / 100.0;
    if (rounded < 0.01) return {};
    return sign + formatCreditNumber(rounded);
}

QVariantMap Usage::creditInfo(const QVariantMap &provider) {
    QVariantMap empty{{QStringLiteral("known"), false}, {QStringLiteral("visible"), false}};
    if (!provider[QStringLiteral("error")].isNull() || !provider[QStringLiteral("is_success")].toBool()) return empty;
    const bool providerStale = provider[QStringLiteral("stale")].toBool();
    const auto details = provider[QStringLiteral("usage_details")].toMap();

    // 1. Structured non-USD credit balances (e.g. ChatGPT/Codex credits, Antigravity AI credits).
    const auto credits = details[QStringLiteral("credits")].toMap();
    if (known(credits)) {
        const bool unlimited = credits[QStringLiteral("unlimited")].toBool();
        const bool hasRemaining = !credits[QStringLiteral("remaining")].isNull();
        const double remaining = hasRemaining ? credits[QStringLiteral("remaining")].toDouble() : 0.0;
        if (unlimited || hasRemaining) {
            const bool stale = providerStale || credits[QStringLiteral("state")] == QStringLiteral("stale");
            const bool limitReached = credits[QStringLiteral("limit_reached")].toBool();
            const QString unit = credits[QStringLiteral("unit")].toString().isEmpty()
                ? QStringLiteral("credits") : credits[QStringLiteral("unit")].toString();
            const QString heading = credits[QStringLiteral("label")].toString().isEmpty()
                ? QStringLiteral("Credits") : credits[QStringLiteral("label")].toString();
            const QString valueText = unlimited ? QStringLiteral("Unlimited") : formatCreditNumber(remaining);
            const QString unitText = unlimited ? QStringLiteral("credits") : unitDisplayLabel(unit, heading);
            QStringList tip;
            if (unlimited) tip << (heading + QStringLiteral(": Unlimited"));
            else tip << (heading + QStringLiteral(": ") + valueText + QLatin1Char(' ') + unitText + QStringLiteral(" left"));
            if (limitReached) tip << QStringLiteral("Overage limit reached");
            const QString detail = credits[QStringLiteral("detail_text")].toString();
            if (!detail.isEmpty()) tip << detail;
            if (stale) {
                const QString observed = date(credits[QStringLiteral("observed_at")]);
                tip << (observed.isEmpty() ? QStringLiteral("Previously reported") : QStringLiteral("Previously reported · ") + observed);
            }
            return {
                {QStringLiteral("known"), true},
                {QStringLiteral("visible"), unlimited || remaining > 0.0},
                {QStringLiteral("kind"), QStringLiteral("credits")},
                {QStringLiteral("unit"), unit},
                {QStringLiteral("label"), heading},
                {QStringLiteral("amount"), remaining},
                {QStringLiteral("unlimited"), unlimited},
                {QStringLiteral("limitReached"), limitReached},
                {QStringLiteral("stale"), stale},
                {QStringLiteral("valueText"), valueText},
                {QStringLiteral("unitText"), unitText},
                {QStringLiteral("tooltip"), tip.join(QLatin1Char('\n'))},
                {QStringLiteral("source"), QStringLiteral("details_credits")},
            };
        }
    }

    // 2. Structured USD prepaid credit balances (Claude, Grok, Cursor, OpenCode Go, Muse).
    const auto finances = details[QStringLiteral("finances")].toMap();
    if (known(finances)) {
        for (const auto &value : finances[QStringLiteral("items")].toList()) {
            const auto item = value.toMap();
            if (item[QStringLiteral("prepaid_remaining_minor")].isNull()) continue;
            const qint64 cents = item[QStringLiteral("prepaid_remaining_minor")].toLongLong();
            const bool stale = providerStale || finances[QStringLiteral("state")] == QStringLiteral("stale");
            const QString valueText = formatUsdMinor(cents);
            QStringList tip;
            QString head = QStringLiteral("Prepaid credits: ") + valueText + QStringLiteral(" USD");
            if (item[QStringLiteral("scope")].toMap()[QStringLiteral("kind")] == QStringLiteral("team"))
                head += QStringLiteral(" (team)");
            tip << head;
            if (!item[QStringLiteral("auto_top_up_enabled")].isNull())
                tip << (item[QStringLiteral("auto_top_up_enabled")].toBool() ? QStringLiteral("Auto top-up enabled") : QStringLiteral("Auto top-up off"));
            if (stale) {
                const QString observed = date(finances[QStringLiteral("observed_at")]);
                tip << (observed.isEmpty() ? QStringLiteral("Previously reported") : QStringLiteral("Previously reported · ") + observed);
            }
            return {
                {QStringLiteral("known"), true},
                {QStringLiteral("visible"), cents > 0},
                {QStringLiteral("kind"), QStringLiteral("usd")},
                {QStringLiteral("unit"), QStringLiteral("USD")},
                {QStringLiteral("label"), QStringLiteral("Credits")},
                {QStringLiteral("amount"), static_cast<double>(cents)},
                {QStringLiteral("unlimited"), false},
                {QStringLiteral("limitReached"), false},
                {QStringLiteral("stale"), stale},
                {QStringLiteral("valueText"), valueText},
                {QStringLiteral("unitText"), QStringLiteral("credits")},
                {QStringLiteral("tooltip"), tip.join(QLatin1Char('\n'))},
                {QStringLiteral("source"), QStringLiteral("details_finances")},
            };
        }
    }

    // 3. Legacy fallback for older servers emitting a status-only "credits" bucket.
    for (const auto &value : provider[QStringLiteral("buckets")].toList()) {
        const auto bucket = value.toMap();
        if (bucket[QStringLiteral("id")] != QStringLiteral("credits") || Usage::isPercent(bucket)) continue;
        const QString status = bucket[QStringLiteral("status_text")].toString().trimmed();
        if (status.compare(QStringLiteral("Unlimited credits"), Qt::CaseInsensitive) == 0) {
            return {
                {QStringLiteral("known"), true},
                {QStringLiteral("visible"), true},
                {QStringLiteral("kind"), QStringLiteral("credits")},
                {QStringLiteral("unit"), QStringLiteral("credits")},
                {QStringLiteral("label"), QStringLiteral("Credits")},
                {QStringLiteral("amount"), 0.0},
                {QStringLiteral("unlimited"), true},
                {QStringLiteral("limitReached"), false},
                {QStringLiteral("stale"), providerStale},
                {QStringLiteral("valueText"), QStringLiteral("Unlimited")},
                {QStringLiteral("unitText"), QStringLiteral("credits")},
                {QStringLiteral("tooltip"), QStringLiteral("Credits: Unlimited")},
                {QStringLiteral("source"), QStringLiteral("legacy_bucket")},
            };
        }
        static const QRegularExpression legacyPattern(QStringLiteral("^([0-9][0-9,]*(?:\\.[0-9]+)?)\\s+credits\\s+left$"), QRegularExpression::CaseInsensitiveOption);
        const auto match = legacyPattern.match(status);
        if (!match.hasMatch()) continue;
        QString num = match.captured(1);
        num.remove(QLatin1Char(','));
        bool ok = false;
        const double amount = num.toDouble(&ok);
        if (!ok || !std::isfinite(amount) || amount < 0.0 || amount > 9007199254740991.0) continue;
        const QString valueText = formatCreditNumber(amount);
        QStringList tip{QStringLiteral("Credits: ") + valueText + QStringLiteral(" credits left")};
        const QString detail = bucket[QStringLiteral("detail_text")].toString().trimmed();
        if (!detail.isEmpty()) tip << detail;
        return {
            {QStringLiteral("known"), true},
            {QStringLiteral("visible"), amount > 0.0},
            {QStringLiteral("kind"), QStringLiteral("credits")},
            {QStringLiteral("unit"), QStringLiteral("credits")},
            {QStringLiteral("label"), QStringLiteral("Credits")},
            {QStringLiteral("amount"), amount},
            {QStringLiteral("unlimited"), false},
            {QStringLiteral("limitReached"), false},
            {QStringLiteral("stale"), providerStale},
            {QStringLiteral("valueText"), valueText},
            {QStringLiteral("unitText"), QStringLiteral("credits")},
            {QStringLiteral("tooltip"), tip.join(QLatin1Char('\n'))},
            {QStringLiteral("source"), QStringLiteral("legacy_bucket")},
        };
    }

    return empty;
}
