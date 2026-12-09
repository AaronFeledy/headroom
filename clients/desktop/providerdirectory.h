#pragma once

#include <QJsonObject>
#include <QVariantList>
#include <QVariantMap>
#include <functional>
#include <optional>

struct DesktopSettings;

namespace ProviderDirectory {
struct Entry {
    QString id, name;
    bool enabled;
    QString lockedBy;
    QVariantMap terms;
    // Sanitised `cli` field: empty when the server sent none or an unreadable one.
    QVariantMap cli;
};

std::optional<Entry> parseEntry(const QJsonValue &value);
std::optional<QList<Entry>> parse(const QJsonObject &reply);
QVariantMap parseTerms(const QJsonValue &value);
QVariantMap parseCli(const QJsonValue &value, const QString &id);
// The one install command the desktop shows and copies, never the server's bytes.
inline const QString installCommand = QStringLiteral("headroom providers install antigravity");
QString lockNote(const Entry &entry);
QString hideMode(const DesktopSettings &settings, const QString &key);
bool needsSignIn(const QString &state);
using LoginCopy = std::function<QVariantMap(const QVariantMap &)>;
struct Readings {
    const QVariantList &rows;
    const DesktopSettings &settings;
    LoginCopy loginCopy;
};
QVariantList merge(const QList<Entry> &directory, const Readings &readings);
}
