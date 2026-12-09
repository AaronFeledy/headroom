#include "providerdirectory.h"
#include "settings.h"
#include "usage.h"
#include <QJsonArray>
#include <QRegularExpression>
#include <QUrl>
#include <algorithm>

namespace ProviderDirectory {
namespace {
const QList<QPair<QString, QString>> catalog{
    {"claude", "Claude"}, {"codex", "Codex"}, {"cursor", "Cursor"}, {"grok", "Grok"},
    {"opencodego", "OpenCodeGo"}, {"musecode", "MuseCode"}, {"antigravity", "Antigravity"}, {"muse", "Muse"}
};
const QStringList cliPlatforms{"linux_amd64", "linux_arm64", "linux_amd64_musl", "linux_arm64_musl",
    "darwin_amd64", "darwin_arm64", "windows_amd64", "windows_arm64"};

bool printable(const QString &text) {
    return std::all_of(text.begin(), text.end(), [](QChar character) { return character.isPrint(); });
}

// Absolute on the server's own platform, which may not be this computer's.
bool absolutePath(const QString &path) {
    static const QRegularExpression windows(QStringLiteral("\\A(?:[A-Za-z]:[\\\\/]|\\\\\\\\)"));
    return path.startsWith('/') || windows.match(path).hasMatch();
}
}

QVariantMap parseCli(const QJsonValue &value, const QString &id) {
    const auto cli = value.toObject();
    const auto state = cli.value("state").toString();
    if (state != "present" && state != "managed" && state != "missing") return {};
    static const QRegularExpression version(QStringLiteral("\\A\\d{1,5}\\.\\d{1,5}\\.\\d{1,5}\\z"));
    const auto command = cli.value("command").toString();
    const auto reported = cli.value("version").toString();
    const auto platform = cli.value("platform").toString();
    const auto directory = cli.value("install_dir").toString();
    return {{"state", state},
        {"command", command.size() <= 40 && printable(command) ? command : QString()},
        {"version", version.match(reported).hasMatch() ? reported : QString()},
        {"installable", cli.value("installable").toBool(false)},
        {"platform", cliPlatforms.contains(platform) ? platform : QString()},
        {"install_dir", directory.size() <= 400 && printable(directory) && absolutePath(directory) ? directory : QString()},
        {"has_install_command", id == "antigravity" && cli.value("install_command").toString() == installCommand}};
}

QVariantMap parseTerms(const QJsonValue &value) {
    const auto terms = value.toObject();
    const auto id = terms.value("id").toString();
    const auto text = terms.value("text").toString();
    if (id.isEmpty() || text.isEmpty()) return {};
    QVariantList links;
    for (const auto &value : terms.value("links").toArray()) {
        const auto link = value.toObject();
        const auto label = link.value("label").toString();
        const auto address = link.value("url").toString();
        const QUrl url(address, QUrl::StrictMode);
        if (!label.isEmpty() && url.isValid() && url.scheme() == "https" && !url.host().isEmpty() && url.userInfo().isEmpty())
            links.append(QVariantMap{{"label", label}, {"url", address}});
    }
    return {{"id", id}, {"text", text}, {"links", links}};
}

std::optional<Entry> parseEntry(const QJsonValue &value) {
    const auto object = value.toObject();
    const auto id = object.value("id").toString();
    const auto name = object.value("name").toString();
    const auto enabled = object.value("enabled");
    if (!catalog.contains({id, name}) || !enabled.isBool()) return std::nullopt;
    const auto termsValue = object.value("terms");
    const auto terms = parseTerms(termsValue);
    if ((id == "muse" || termsValue.isObject()) && terms.isEmpty()) return std::nullopt;
    return Entry{id, name, enabled.toBool(), object.value("locked_by").toString(), terms, parseCli(object.value("cli"), id)};
}

std::optional<QList<Entry>> parse(const QJsonObject &reply) {
    const auto entries = reply.value("providers").toArray();
    QList<Entry> directory;
    for (const auto &[id, name] : catalog) {
        std::optional<Entry> found;
        for (const auto &value : entries) {
            if (value.toObject().value("id").toString() != id) continue;
            if (found) return std::nullopt;
            found = parseEntry(value);
            if (!found) return std::nullopt;
        }
        if (!found) return std::nullopt;
        directory.append(*found);
    }
    return directory;
}

QString lockNote(const Entry &entry) {
    if (entry.lockedBy == "environment")
        return QStringLiteral("Set by USAGE_PROVIDER_%1_ENABLED on the server.").arg(entry.id.toUpper());
    if (entry.lockedBy == "config_unwritable")
        return QStringLiteral("The server couldn't save its config file. Fix its permissions, then try again.");
    return {};
}

QString hideMode(const DesktopSettings &settings, const QString &key) {
    if (settings.pinnedHiddenProviders.contains(key)) return QStringLiteral("pinned");
    if (settings.hiddenProviders.contains(key)) return QStringLiteral("until_sign_in");
    return {};
}

bool needsSignIn(const QString &state) {
    return state == QStringLiteral("signed_out") || state == QStringLiteral("expired");
}

QVariantList merge(const QList<Entry> &directory, const Readings &readings) {
    QVariantList result, extraAccounts;
    QHash<QString, QVariantMap> builtIns;
    const auto describe = [&](const QVariantMap &row, const Entry *entry) {
        const QString name = entry ? entry->name : row.value("provider_name").toString();
        const QString key = row.isEmpty() ? name : Usage::rowKey(row);
        const auto authState = row.value("auth").toMap().value("state").toString();
        const bool enabled = !entry || entry->enabled;
        const bool absent = Usage::isAbsent(row);
        const auto hiddenAs = hideMode(readings.settings, key);
        QString status = "connected", text = "Connected";
        if (!enabled) { status = "off"; text = "Off"; }
        else if (row.isEmpty()) { status = "waiting"; text = "Waiting for a reading"; }
        else if (absent) { status = "not_found"; text = "Not found"; }
        else if (needsSignIn(authState) || (authState.isEmpty() && row.value("needs_reauth").toBool())) {
            status = "needs_sign_in"; text = "Needs sign-in";
        }
        const auto copy = row.isEmpty() ? QVariantMap{} : readings.loginCopy(row);
        return QVariantMap{{"provider_name", name}, {"display_name", Usage::displayName(name)}, {"row_key", key},
            {"status", status}, {"status_text", text}, {"hidden", !hiddenAs.isEmpty()}, {"hide_mode", hiddenAs},
            {"can_hide", enabled && !row.isEmpty() && !absent && hiddenAs.isEmpty()},
            {"command", copy.value("command").toString()}, {"url", copy.value("url").toString()},
            {"site", copy.value("site").toString()}, {"connect_lines", copy.value("lines").toStringList()},
            {"id", entry ? entry->id : QString()}, {"enabled", enabled}, {"can_toggle", entry && entry->lockedBy != "environment"},
            {"toggle_note", entry ? lockNote(*entry) : QString()}, {"terms", entry ? entry->terms : QVariantMap{}},
            {"busy", false}, {"error", QString()}};
    };
    for (const auto &value : readings.rows) {
        const auto row = value.toMap();
        const auto name = row.value("provider_name").toString();
        if (!row.value("account").isNull()) extraAccounts.append(describe(row, nullptr));
        else builtIns.insert(name, row);
    }
    if (directory.isEmpty()) {
        for (const auto &provider : catalog) {
            const auto row = builtIns.take(provider.second);
            if (!row.isEmpty()) result.append(describe(row, nullptr));
        }
    } else {
        for (const auto &entry : directory)
            result.append(describe(builtIns.take(entry.name), &entry));
    }
    // A newer server can have rows we don't know how to toggle.
    if (!builtIns.isEmpty()) {
        for (const auto &value : readings.rows) {
            const auto row = value.toMap();
            if (builtIns.remove(row.value("provider_name").toString())) result.append(describe(row, nullptr));
        }
    }
    result.append(extraAccounts);
    return result;
}
}
