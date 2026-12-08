#include <QCoreApplication>
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QThread>
#include <cstdio>

// Stands in for `headroom-cli providers install`: it prints scripted protocol
// lines chosen by the last segment of --expect-dir. It never downloads or runs anything.
namespace {
void line(const QByteArray &text) {
    fwrite(text.constData(), 1, size_t(text.size()), stdout);
    fputc('\n', stdout);
    fflush(stdout);
}
void event(const QJsonObject &object) {
    auto value = object;
    value["schema"] = 1;
    line(QJsonDocument(value).toJson(QJsonDocument::Compact));
}
void progress() {
    event({{"event", "progress"}, {"phase", "checking"}});
    event({{"event", "progress"}, {"phase", "downloading"}, {"version", "1.5.26"}, {"bytes_done", 52428800}, {"bytes_total", 133000000}});
}
void installed() { event({{"event", "done"}, {"outcome", "installed"}, {"version", "1.5.26"}, {"durable", true}}); }
}

int main(int argc, char **argv) {
    QCoreApplication app(argc, argv);
    const auto args = app.arguments().mid(1);
    QJsonArray seen;
    for (const auto *name : {"USAGE_AUTH_TOKEN", "USAGE_CONFIG", "HEADROOM_AUTH_TOKEN", "HEADROOM_AUTH_TOKEN_FILE",
             "HEADROOM_CREDENTIAL_SNAPSHOT_ROOT", "HEADROOM_PUBLIC_LAUNCHER_PID", "HEADROOM_PUBLIC_LAUNCHER_PATH",
             "HEADROOM_PUBLIC_LAUNCHER_TOKEN", "HEADROOM_INSTALL_ROOT"})
        if (qEnvironmentVariableIsSet(name)) seen.append(QString::fromLatin1(name));
    QFile record(qEnvironmentVariable("HEADROOM_TOOL_FIXTURE_RECORD"));
    if (!record.fileName().isEmpty() && record.open(QIODevice::WriteOnly | QIODevice::Append)) {
        record.write(QJsonDocument(QJsonObject{{"arguments", QJsonArray::fromStringList(args)}, {"environment", seen}})
            .toJson(QJsonDocument::Compact) + '\n');
        record.close();
    }
    const int at = args.indexOf("--expect-dir");
    if (at < 0 || at + 1 >= args.size()) return 2;
    const QString script = QFileInfo(args.at(at + 1)).fileName();
    if (script == "installed") { progress(); event({{"event", "progress"}, {"phase", "unpacking"}, {"version", "1.5.26"}});
        event({{"event", "progress"}, {"phase", "finishing"}, {"version", "1.5.26"}}); installed(); return 0; }
    if (script == "updated") { event({{"event", "done"}, {"outcome", "updated"}, {"version", "1.5.27"}, {"durable", true}}); return 0; }
    if (script == "current") { event({{"event", "done"}, {"outcome", "current"}, {"version", "1.5.26"}}); return 0; }
    if (script == "not-durable") { event({{"event", "done"}, {"outcome", "installed"}, {"version", "1.5.26"}, {"durable", false}}); return 0; }
    if (script == "no-durable") { event({{"event", "done"}, {"outcome", "updated"}, {"version", "1.5.26"}}); return 0; }
    if (script == "unknown-total") {
        event({{"event", "progress"}, {"phase", "downloading"}, {"bytes_done", 10485760}, {"bytes_total", QJsonValue::Null}});
        QThread::msleep(200);
        installed(); return 0;
    }
    if (script.startsWith("failed-")) { event({{"event", "failed"}, {"code", script.mid(7)}}); return 1; }
    if (script == "unknown-event") { event({{"event", "later"}, {"detail", "x"}}); installed(); return 0; }
    if (script == "oversized") { event({{"event", "progress"}, {"phase", "checking"}, {"padding", QString(600, 'x')}}); installed(); return 0; }
    if (script == "garbage") { line("not json"); installed(); return 0; }
    if (script == "no-terminal") { progress(); return 0; }
    if (script == "wrong-schema") { line(R"({"schema":2,"event":"done","outcome":"installed","version":"1.5.26"})"); return 0; }
    if (script == "twice") { installed(); installed(); return 0; }
    if (script == "unterminated") { fputs(R"({"schema":1,"event":"done","outcome":"installed","version":"1.5.26"})", stdout); return 0; }
    if (script == "cancellable" || script == "cancel-after-switch") {
        progress();
        QFile input;
        if (!input.open(stdin, QIODevice::ReadOnly)) return 3;
        input.readAll(); // Returns at EOF: the desktop closed stdin.
        if (script == "cancel-after-switch") { installed(); return 0; }
        event({{"event", "failed"}, {"code", "cancelled"}});
        return 1;
    }
    if (script == "stubborn") { progress(); QThread::sleep(60); return 0; }
    if (script == "wait") {
        progress();
        const QString release = qEnvironmentVariable("HEADROOM_TOOL_FIXTURE_RELEASE");
        for (int i = 0; i < 3000 && !QFile::exists(release); ++i) QThread::msleep(20);
        installed();
        return 0;
    }
    return 4;
}
