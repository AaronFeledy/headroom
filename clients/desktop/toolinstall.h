#pragma once

#include <QObject>
#include <QPointer>
#include <QProcess>
#include <QTimer>
#include <functional>
#include <optional>

struct ToolInstallOptions {
    // The desktop application file; the helper is the adjacent headroom-cli.
    QString applicationPath;
    // Whether this installation may run its helper now (verified CLI, no update busy).
    std::function<bool()> gate;
    int cancelGraceMs = 3000;
    int watchdogMs = 50 * 60 * 1000;
    // Receives only authored summaries, never helper output.
    std::function<void(const QString &)> diagnostic;
};

// Runs `headroom-cli providers install <id> --yes --progress-json --expect-dir <dir>`
// and reads its NDJSON protocol. Every text it shows is authored here.
class ToolInstallService final : public QObject {
    Q_OBJECT
public:
    explicit ToolInstallService(ToolInstallOptions options = {}, QObject *parent = nullptr);
    ~ToolInstallService() override;
    bool available() const;
    bool running() const { return m_state == State::Running; }
    QString state() const { return stateName(m_state); }
    QString providerId() const { return m_providerId; }
    QString statusText() const { return m_status; }
    qint64 bytesDone() const { return m_bytesDone; }
    // -1 when the helper doesn't know the size.
    qint64 bytesTotal() const { return m_bytesTotal; }
    // Starts nothing unless available(), idle or finished, and the request is valid.
    bool start(const QString &id, const QString &expectDir);
    // Closes the helper's stdin; a helper that hasn't exited after the grace period is killed.
    void cancel();
    // Returns a finished install to idle.
    void dismiss();
signals:
    void changed();
    void finished();
private:
    enum class State { Idle, Running, Succeeded, Failed, Cancelled, Unconfirmed };
    static QString stateName(State state);
    static bool allowed(State from, State to);
    void enter(State next);
    QString helperPath() const;
    void readOutput();
    void acceptLine(const QByteArray &line);
    void finish();
    void log(const QString &message) const;
    ToolInstallOptions m_options;
    QPointer<QProcess> m_process;
    QTimer m_watchdog, m_grace;
    QByteArray m_buffer;
    State m_state = State::Idle;
    // Set by a valid terminal line; anything after it makes the outcome unknown.
    std::optional<State> m_outcome;
    QString m_outcomeText;
    bool m_violation = false;
    QString m_providerId, m_status;
    qint64 m_bytesDone = 0, m_bytesTotal = -1;
};
