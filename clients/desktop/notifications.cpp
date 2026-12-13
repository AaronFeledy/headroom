#include "notifications.h"
#include "usage.h"
#include <QRegularExpression>
#include <cmath>
#include <algorithm>
#include <utility>

namespace {
void replaceTarget(QVariantList &items, const QVariantMap &event) {
    const auto target = event.value("target").toString();
    items.erase(std::remove_if(items.begin(), items.end(), [&](const QVariant &item) {
        return item.toMap().value("target").toString() == target;
    }), items.end());
    if (items.size() == Notifications::MaxPending) items.removeFirst();
    items.append(event);
}
}

void Notifications::post(const QString &target, const QString &title, const QString &message, int severity, const QVariantMap &details) {
    if (target.isEmpty()) return;
    auto event = details;
    event.insert("target", target); event.insert("title", title);
    event.insert("message", message); event.insert("severity", severity);
    replaceTarget(m_pending, event);
    emit pendingChanged();
    emit desktopNotification(title, message, severity);
}

void Notifications::present() {
    if (m_pending.isEmpty()) return;
    for (const auto &event : std::as_const(m_pending)) {
        replaceTarget(m_presented, event.toMap());
        m_highlights.insert(event.toMap().value("target").toString());
    }
    // Bound presentation state too, even if events keep arriving while open.
    QSet<QString> retained;
    for (const auto &event : std::as_const(m_presented)) retained.insert(event.toMap().value("target").toString());
    m_highlights.intersect(retained);
    m_pending.clear();
    emit pendingChanged();
    emit presentationChanged();
}

void Notifications::endPresentation() {
    m_presented.clear(); m_highlights.clear();
    emit presentationChanged();
}

bool Notifications::claimHighlight(const QString &target) { return m_highlights.remove(target); }

void Notifications::observeUpdate(const QString &state, const QString &version, const QString &message, bool enabled) {
    if (state != "available" && state != "staged" && state != "failed") return;
    // Repeated checks of the same version do not re-arm a dismissed notification.
    const QString episode = version + (state == "failed" ? message : QString());
    if (m_updateEpisodes.contains(state) && m_updateEpisodes.value(state) == episode) return;
    m_updateEpisodes.insert(state, episode);
    if (!enabled) return;
    const QString title = state == "available" ? "Headroom update available"
        : state == "staged" ? "Headroom is ready to restart" : "Headroom update needs attention";
    post("desktopUpdate", title, message, state == "failed" ? 2 : 0);
}

void Notifications::resetBankedResetBaseline(const QString &provider) {
    if (provider.isEmpty()) m_bankedResetBaselines.clear();
    else m_bankedResetBaselines.remove(provider);
    const auto matchesCounter = [&](const QString &target) {
        return provider.isEmpty() ? target.startsWith("bankedResets_") : target == "bankedResets_" + provider;
    };
    const auto removeCounter = [&](QVariantList &items) {
        const auto before = items.size();
        items.erase(std::remove_if(items.begin(), items.end(), [&](const QVariant &item) {
            return matchesCounter(item.toMap().value("target").toString());
        }), items.end());
        return items.size() != before;
    };
    const bool pendingChangedValue = removeCounter(m_pending);
    const bool presentationChangedValue = removeCounter(m_presented);
    for (auto it = m_highlights.begin(); it != m_highlights.end();) {
        if (matchesCounter(*it))
            it = m_highlights.erase(it);
        else ++it;
    }
    if (pendingChangedValue) emit pendingChanged();
    if (presentationChangedValue) emit presentationChanged();
}

void Notifications::observeBankedResetCount(const QString &provider, qint64 count, const QString &accountFingerprint, bool enabled) {
    if (count < 0) return; // Unavailable data is not a zero balance.
    if (accountFingerprint != m_bankedResetBaselines.value(provider).accountFingerprint) resetBankedResetBaseline(provider);
    auto &baseline = m_bankedResetBaselines[provider];
    const auto before = baseline.count;
    baseline.count = count; baseline.accountFingerprint = accountFingerprint;
    if (before < 0 || count == before || !enabled) return;
    postBankedChange(provider, before, count);
}

void Notifications::postBankedChange(const QString &provider, qint64 before, qint64 count) {
    const auto delta = count - before;
    // Report what the snapshot establishes; decreases need not mean expiry.
    const QString title = Usage::displayName(provider) + (delta > 0 ? " banked resets increased" : " banked resets decreased");
    const QString message = QString("Banked resets changed from %1 to %2 (%3%4).")
        .arg(before).arg(count).arg(delta > 0 ? "+" : "").arg(delta);
    post("bankedResets_" + provider, title, message, delta < 0 ? 2 : 0,
        {{"delta", delta}, {"previousCount", before}, {"count", count}});
}

void Notifications::observeServerEvents(const QVariantMap &provider, bool enabled, bool unused) {
    // A pending poll decision cannot establish the connection's baseline.
    if (provider.value("usage_events").isNull()) return;
    const auto key = Usage::rowKey(provider);
    const auto name = provider.value("provider_name").toString();
    const auto display = Usage::displayName(name);
    const bool baseline = !m_eventCursors.contains(key);
    auto &cursor = m_eventCursors[key];
    static const QRegularExpression eventId(QStringLiteral("^[0-9]{19}-[0-9]{2}$"));
    QMap<QString, QVariantMap> latest;
    for (const auto &item : provider.value("usage_events").toList()) {
        const auto event = item.toMap();
        const auto id = event.value("id").toString();
        if (!eventId.match(id).hasMatch() || id <= cursor) continue;
        cursor = id;
        if (baseline || !enabled || !provider.value("is_success").toBool()) continue;
        const auto meter = event.value("meter").toString();
        const auto kind = event.value("kind").toString();
        if (kind == "unused_allowance" && !unused) continue;
        // A weekly meter can reset early and qualify for a reminder in the same poll.
        const auto group = kind == "unused_allowance" ? "reminder:" : "usage:";
        latest.insert(meter.isEmpty() ? kind : group + meter, event);
    }
    const auto now = QDateTime::currentSecsSinceEpoch();
    for (const auto &event : std::as_const(latest)) {
        const auto kind = event.value("kind").toString();
        const auto meter = event.value("meter").toString();
        QVariantMap bucket;
        for (const auto &entry : provider.value("buckets").toList()) {
            if (entry.toMap().value("id") == meter) bucket = entry.toMap();
        }
        const auto label = bucket.value("label").toString();
        if (!meter.isEmpty() && label.isEmpty()) continue;
        const auto used = bucket.value("utilization").toDouble();
        const auto target = "meter_" + name + "_" + meter;
        const auto title = display + " · " + label;
        const auto boundary = event.value("boundary").toLongLong();
        const auto remaining = boundary > now ? Usage::remainingText(boundary - now) : QString();
        if (kind == "banked_changed") {
            const auto count = event.value("count").toLongLong();
            const auto previous = event.value("previous").toLongLong();
            const auto current = provider.value("rate_limit_reset_credits").toMap().value("available_count");
            if (!current.isNull() && count == current.toLongLong() && count >= 0 && previous >= 0 && previous != count)
                postBankedChange(name, previous, count);
        } else if (kind == "banked_expiring" && !remaining.isEmpty()) {
            const auto where = provider.value("rate_limit_reset_credits").isNull() ? "providerCard_" : "bankedResets_";
            post(where + name, display + " · Banked reset expiring", "A banked reset expires in " + remaining + ".",
                 event.value("lead_hours").toInt() == 1 ? 2 : 0);
        } else if (kind == "unused_allowance" && used <= 75 && !remaining.isEmpty()) {
            post(target, title + " · Unused allowance", "At least 25% remains. The allowance resets in " + remaining + ".");
        } else if (kind == "quota_reset" && used == 0 && event.value("early").toBool()) {
            post(target, title + " · Usage reset early", "Usage dropped to zero before the scheduled reset.",
                 0, {{"kind", "earlyUsageReset"}, {"provider", name}});
        } else if (kind == "session_restored" && used < 99.5) {
            post(target, title + " · Available again", "The session allowance is available again.");
        } else if (kind == "quota_reached" && used >= 100 && (!boundary || boundary > now)) {
            post(target, title + " · Limit reached", remaining.isEmpty() ? "The allowance is used up."
                : "The allowance resets in " + remaining + ".", 3);
        } else if (kind == "quota_low" && (!boundary || boundary > now)) {
            const int level = event.value("level").toInt();
            if ((level == 2 || level == 3) && bucket.value("warning_level").toInt() == level)
                post(target, title + " · " + Usage::warningName(Usage::WarningLevel(level)),
                     "Usage is approaching the limit.", level);
        }
    }
}

void Notifications::resetAutomaticResetBaseline(const QString &provider) {
    if (provider.isEmpty()) m_automaticResetBaselines.clear();
    else m_automaticResetBaselines.remove(provider);
}

void Notifications::observeAutomaticReset(const QString &provider, const QVariantMap &event, bool enabled) {
    const QString at = event.value("at").toString();
    const auto baseline = m_automaticResetBaselines.constFind(provider);
    if (baseline == m_automaticResetBaselines.cend()) {
        // The first observation of this provider's automation state establishes
        // the baseline even when no event has happened yet, so the first event
        // on this connection is still news rather than becoming that baseline.
        m_automaticResetBaselines.insert(provider, at);
        return;
    }
    if (at.isEmpty() || baseline.value() == at) return;
    m_automaticResetBaselines.insert(provider, at);
    const QString type = event.value("event").toString();
    if (type == "requested") return;
    const QString outcome = event.value("outcome").toString();
    const QString reason = event.value("reason").toString();
    if (type == "canceled" && (reason == "user" || reason == "manual_reset")) return;
    QString message;
    int severity = 1;
    if (type == "completed" && outcome == "reset") {
        const QString kind = event.value("kind").toString();
        message = kind.isEmpty() ? QStringLiteral("An automatic reset was used.")
            : QStringLiteral("An automatic reset was used (%1).").arg(kind);
        severity = 0;
    } else if (type == "completed") {
        QString answer;
        if (outcome == "already_redeemed")
            answer = QStringLiteral("the reset was already redeemed");
        else if (outcome == "nothing_to_reset")
            answer = QStringLiteral("there was no usage to reset");
        else if (outcome == "no_credit")
            answer = QStringLiteral("no banked reset was available");
        else if (outcome == "unavailable")
            answer = QStringLiteral("the reset was not applied");
        else if (outcome.isEmpty())
            answer = QStringLiteral("the provider gave no answer");
        else
            answer = QStringLiteral("the provider answered %1").arg(outcome);
        message = QStringLiteral("An automatic reset was requested, but %1.").arg(answer);
    } else if (type == "failed") {
        if (reason == "outcome_unknown")
            message = QStringLiteral("The automatic reset result is unknown. Check the provider.");
        else if (reason == "refused")
            message = QStringLiteral("The automatic reset could not be requested because the provider refused. No reset was used.");
        else if (reason == "state_unavailable")
            message = QStringLiteral("The automatic reset could not be requested because the server state was unavailable. No reset was used.");
        else
            message = QStringLiteral("The automatic reset could not be requested. No reset was used.");
        severity = 2;
    } else if (type == "canceled") {
        if (reason == "window_ended")
            message = QStringLiteral("Automatic reset canceled because the weekly window ended.");
        else if (reason == "identity_changed")
            message = QStringLiteral("Automatic reset canceled because the account or weekly window changed.");
        else if (reason == "kind_unavailable")
            message = QStringLiteral("Automatic reset canceled because that banked reset is no longer available.");
        else if (reason == "no_trigger")
            message = QStringLiteral("Automatic reset canceled because it no longer applies to a usage meter.");
        else if (reason == "below_floor")
            message = QStringLiteral("Automatic reset canceled because weekly usage is below 90%.");
        else if (reason == "no_credits")
            message = QStringLiteral("Automatic reset canceled because no banked resets are available.");
        else
            message = QStringLiteral("Automatic reset canceled. No reset was requested.");
    } else {
        return;
    }
    if (!enabled) return;
    post("providerCard_" + provider, Usage::displayName(provider) + " · Automatic reset", message, severity);
}

void Notifications::resetUsageBaseline(const QString &provider) {
    if (provider.isEmpty()) m_usageBaselines.clear();
    else m_usageBaselines.remove(provider);
    const auto removeEvents = [&](QVariantList &items) {
        const auto before = items.size();
        items.erase(std::remove_if(items.begin(), items.end(), [&](const QVariant &item) {
            const auto event = item.toMap();
            if (event.value("kind").toString() != "earlyUsageReset"
                || (!provider.isEmpty() && event.value("provider").toString() != provider)) return false;
            m_highlights.remove(event.value("target").toString());
            return true;
        }), items.end());
        return items.size() != before;
    };
    const bool pendingChangedValue = removeEvents(m_pending);
    const bool presentationChangedValue = removeEvents(m_presented);
    if (pendingChangedValue) emit pendingChanged();
    if (presentationChangedValue) emit presentationChanged();
}

void Notifications::observeUsage(const QVariantList &providers, bool enabled, const QDateTime &now,
                                 const QSet<QString> &superseded, const QSet<QString> &mutedProviders) {
    if (!now.isValid()) return;
    // Use the OLD deadline: a provider can restart the whole window when it
    // clears usage. Ignore routine rollovers, clock drift, and resets so close
    // to the scheduled one that they are not useful to call out.
    constexpr qint64 resetGraceSeconds = 15 * 60;
    QSet<QString> present;
    for (const auto &value : providers) {
        const auto provider = value.toMap();
        const auto name = provider.value("provider_name").toString();
        if (provider.contains("usage_events")) continue;
        const bool notify = enabled && !mutedProviders.contains(name);
        present.insert(name);
        if (!provider.value("is_success").toBool()) {
            // Temporary failures are not zero readings. Reauthentication may
            // select a different account, so its next reading is a baseline.
            if (provider.value("needs_reauth").toBool()) resetUsageBaseline(name);
            continue;
        }
        const auto fingerprint = provider.value("rate_limit_reset_credits").toMap()
            .value("account_fingerprint").toString();
        const auto subtitle = provider.value("subtitle").toString();
        const auto prior = m_usageBaselines.constFind(name);
        if (prior != m_usageBaselines.cend()
            && (prior->accountFingerprint != fingerprint || prior->subtitle != subtitle))
            resetUsageBaseline(name);
        auto &baseline = m_usageBaselines[name];
        baseline.accountFingerprint = fingerprint;
        baseline.subtitle = subtitle;
        QHash<QString, UsageSample> readings;
        for (const auto &item : provider.value("buckets").toList()) {
            const auto bucket = item.toMap();
            if (!Usage::isPercent(bucket)) continue;
            const auto id = bucket.value("id").toString();
            bool valid = false;
            const double used = bucket.value("utilization").toDouble(&valid);
            if (id.isEmpty() || !valid || !std::isfinite(used) || used < 0 || used > 100) continue;
            const auto reset = QDateTime::fromString(bucket.value("resets_at").toString(), Qt::ISODateWithMs);
            const auto before = baseline.buckets.constFind(id);
            if (before != baseline.buckets.cend() && before->utilization > 0 && used == 0
                && before->resetsAt.isValid() && now < before->resetsAt.addSecs(-resetGraceSeconds)
                && notify && !superseded.contains("meter_" + name + "_" + id)) {
                const auto label = bucket.value("label").toString();
                post("meter_" + name + "_" + id, Usage::displayName(name) + " · " + label + " · Usage reset early",
                    QString("%1 usage dropped from %2% to 0% before its scheduled reset.")
                        .arg(label).arg(before->utilization, 0, 'f', 1), 0,
                    {{"kind", "earlyUsageReset"}, {"provider", name}});
            }
            // Disabled alerts still advance the baseline; unchanged zeroes do
            // not re-arm attention. Missing meters are never treated as zero.
            readings.insert(id, {used, reset});
        }
        baseline.buckets = std::move(readings);
    }
    for (const auto &name : m_usageBaselines.keys())
        if (!present.contains(name)) resetUsageBaseline(name);
}
