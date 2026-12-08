#include "toolinstall.h"
#include "statemachine.h"

#include <QCoreApplication>
#include <QDir>
#include <QFileInfo>
#include <QJsonDocument>
#include <QJsonObject>
#include <QProcessEnvironment>
#include <QRegularExpression>
#include <algorithm>

namespace {
constexpr qsizetype maximumLine = 512;

QString megabytes(qint64 bytes) { return QString::number(qRound64(double(bytes) / (1024.0 * 1024.0))); }

QString failureText(const QString &code) {
    if (code == "busy") return QStringLiteral("Another agy installation is running. Try again when it finishes.");
    if (code == "other_location")
        return QStringLiteral("This server keeps its tools somewhere else, so installing from here wouldn't help. Run the command on the computer running the server.");
    if (code == "unsupported_platform") return QStringLiteral("Google doesn't publish agy for this computer.");
    if (code == "manifest_unavailable" || code == "download_failed")
        return QStringLiteral("Couldn't download agy from Google. Check your connection and any proxy, then try again.");
    if (code == "manifest_invalid")
        return QStringLiteral("Google's release list wasn't in the expected format, so nothing was installed. Update Headroom, then try again.");
    if (code == "checksum_mismatch")
        return QStringLiteral("The download didn't match Google's checksum, so nothing was installed. Try again.");
    if (code == "archive_invalid") return QStringLiteral("The download wasn't the expected agy package, so nothing was installed.");
    if (code == "no_space") return QStringLiteral("Not enough free disk space. Installing agy needs about 1.3 GB free.");
    if (code == "unsafe_directory")
        return QStringLiteral("Headroom's tools folder, or a folder above it, can be changed by another user or isn't a regular folder, so nothing was installed. Run headroom providers install antigravity in a terminal to see which folder.");
    if (code == "write_failed")
        return QStringLiteral("Couldn't write to Headroom's tools folder. Check its permissions and free space, then try again.");
    return QStringLiteral("agy wasn't installed. Nothing was changed. Try again.");
}

bool validDirectory(const QString &path) {
    return QDir::isAbsolutePath(path) && path.size() <= 400 && std::none_of(path.begin(), path.end(), [](QChar character) {
        return character.category() == QChar::Other_Control;
    });
}
}

QString ToolInstallService::stateName(State state) {
    switch (state) {
    case State::Idle: return QStringLiteral("idle");
    case State::Running: return QStringLiteral("running");
    case State::Succeeded: return QStringLiteral("succeeded");
    case State::Failed: return QStringLiteral("failed");
    case State::Cancelled: return QStringLiteral("cancelled");
    case State::Unconfirmed: return QStringLiteral("unconfirmed");
    }
    Q_UNREACHABLE();
}

bool ToolInstallService::allowed(State from, State to) {
    switch (from) {
    case State::Idle: return to == State::Running;
    case State::Running: return to == State::Succeeded || to == State::Failed || to == State::Cancelled || to == State::Unconfirmed;
    case State::Succeeded:
    case State::Failed:
    case State::Cancelled:
    case State::Unconfirmed: return to == State::Running || to == State::Idle;
    }
    Q_UNREACHABLE();
}

void ToolInstallService::enter(State next) {
    if (!allowed(m_state, next)) reportStateMachineViolation("ToolInstallService", stateName(m_state), stateName(next));
    m_state = next;
}

ToolInstallService::ToolInstallService(ToolInstallOptions options, QObject *parent)
    : QObject(parent), m_options(std::move(options)) {
    m_watchdog.setSingleShot(true);
    m_grace.setSingleShot(true);
    const auto kill = [this] { if (m_process) m_process->kill(); };
    connect(&m_watchdog, &QTimer::timeout, this, kill);
    connect(&m_grace, &QTimer::timeout, this, kill);
}

ToolInstallService::~ToolInstallService() {
    if (!m_process) return;
    auto process = m_process;
    process->disconnect(this);
    // Stdin reaching EOF cancels the helper, so a quitting desktop leaves no partial install behind.
    process->closeWriteChannel();
    if (!process->waitForFinished(qMax(1, m_options.cancelGraceMs))) { process->kill(); process->waitForFinished(1000); }
}

QString ToolInstallService::helperPath() const {
    const QString application = m_options.applicationPath.isEmpty() ? QCoreApplication::applicationFilePath() : m_options.applicationPath;
    return QDir(QFileInfo(application).absolutePath()).filePath(
#ifdef Q_OS_WIN
        QStringLiteral("headroom-cli.exe"));
#else
        QStringLiteral("headroom-cli"));
#endif
}

bool ToolInstallService::available() const {
    if (!m_options.gate || !m_options.gate()) return false;
    const QFileInfo helper(helperPath());
    return helper.isFile() && helper.isExecutable();
}

bool ToolInstallService::start(const QString &id, const QString &expectDir) {
    if (running() || id != QStringLiteral("antigravity") || !validDirectory(expectDir) || !available()) return false;
    enter(State::Running);
    m_providerId = id;
    m_status = QStringLiteral("Checking Google's release…");
    m_bytesDone = 0; m_bytesTotal = -1;
    m_buffer.clear(); m_outcome.reset(); m_outcomeText.clear(); m_violation = false;
    auto process = new QProcess(this);
    m_process = process;
    process->setProgram(helperPath());
#ifdef Q_OS_WIN
    process->setCreateProcessArgumentsModifier([](QProcess::CreateProcessArguments *arguments) { arguments->flags |= 0x08000000; });
#endif
    process->setArguments({QStringLiteral("providers"), QStringLiteral("install"), id, QStringLiteral("--yes"),
        QStringLiteral("--progress-json"), QStringLiteral("--expect-dir"), expectDir});
    auto environment = QProcessEnvironment::systemEnvironment();
    for (const auto *key : {"USAGE_AUTH_TOKEN", "USAGE_CONFIG", "HEADROOM_AUTH_TOKEN", "HEADROOM_AUTH_TOKEN_FILE",
             "HEADROOM_CREDENTIAL_SNAPSHOT_ROOT", "HEADROOM_PUBLIC_LAUNCHER_PID", "HEADROOM_PUBLIC_LAUNCHER_PATH",
             "HEADROOM_PUBLIC_LAUNCHER_TOKEN"})
        environment.remove(QString::fromLatin1(key));
    process->setProcessEnvironment(environment);
    // Helper diagnostics are never shown or logged.
    process->setStandardErrorFile(QProcess::nullDevice());
    connect(process, &QProcess::readyReadStandardOutput, this, &ToolInstallService::readOutput);
    connect(process, &QProcess::errorOccurred, this, [this](QProcess::ProcessError error) {
        if (error == QProcess::FailedToStart) finish();
    });
    connect(process, qOverload<int, QProcess::ExitStatus>(&QProcess::finished), this, &ToolInstallService::finish);
    m_watchdog.start(qMax(1, m_options.watchdogMs));
    log(QStringLiteral("Started the agy installer."));
    // Stdin stays open: closing it is how a cancel reaches the helper.
    process->start();
    emit changed();
    return true;
}

void ToolInstallService::cancel() {
    if (!running() || !m_process || m_grace.isActive()) return;
    log(QStringLiteral("Cancel requested."));
    m_process->closeWriteChannel();
    m_grace.start(qMax(1, m_options.cancelGraceMs));
}

void ToolInstallService::dismiss() {
    if (m_state == State::Idle || running()) return;
    enter(State::Idle);
    m_providerId.clear(); m_status.clear();
    m_bytesDone = 0; m_bytesTotal = -1;
    emit changed();
}

void ToolInstallService::readOutput() {
    if (!m_process) return;
    const auto bytes = m_process->readAllStandardOutput();
    if (m_violation) return;
    m_buffer += bytes;
    qsizetype end;
    while (!m_violation && (end = m_buffer.indexOf('\n')) >= 0) {
        const auto line = m_buffer.first(end);
        m_buffer.remove(0, end + 1);
        acceptLine(line);
    }
    if (m_buffer.size() > maximumLine) m_violation = true;
    if (m_violation) m_buffer.clear();
}

void ToolInstallService::acceptLine(const QByteArray &line) {
    QJsonParseError error;
    const auto document = QJsonDocument::fromJson(line, &error);
    const auto object = document.object();
    const auto schema = object.value("schema");
    // A line after the terminal one, or one outside the protocol, leaves the outcome unknown.
    if (line.size() > maximumLine || error.error != QJsonParseError::NoError || !document.isObject()
        || !schema.isDouble() || schema.toDouble() != 1 || m_outcome) {
        m_violation = true;
        return;
    }
    const auto event = object.value("event").toString();
    static const QRegularExpression versionPattern(QStringLiteral("\\A\\d{1,5}\\.\\d{1,5}\\.\\d{1,5}\\z"));
    if (event == "progress") {
        const auto phase = object.value("phase").toString();
        if (phase == "checking") m_status = QStringLiteral("Checking Google's release…");
        else if (phase == "unpacking") m_status = QStringLiteral("Unpacking…");
        else if (phase == "finishing") m_status = QStringLiteral("Finishing…");
        else if (phase == "downloading") {
            m_bytesDone = qMax<qint64>(0, qint64(object.value("bytes_done").toDouble()));
            const auto total = object.value("bytes_total");
            m_bytesTotal = total.isDouble() && total.toDouble() > 0 ? qint64(total.toDouble()) : -1;
            m_status = m_bytesTotal > 0
                ? QStringLiteral("Downloading agy… %1 of %2 MB").arg(megabytes(m_bytesDone), megabytes(m_bytesTotal))
                : QStringLiteral("Downloading agy… %1 MB").arg(megabytes(m_bytesDone));
        } else return;
        emit changed();
    } else if (event == "done") {
        const auto outcome = object.value("outcome").toString();
        const auto version = object.value("version").toString();
        if (!versionPattern.match(version).hasMatch()) { m_violation = true; return; }
        const auto durable = object.value("durable");
        const bool confirmed = durable.isUndefined() || (durable.isBool() && durable.toBool());
        const QString warning = confirmed ? QString() : QStringLiteral(" Headroom couldn't confirm it is safely on disk.");
        if (outcome == "installed") m_outcomeText = QStringLiteral("Installed agy %1. The first reading can take a minute or two.").arg(version) + warning;
        else if (outcome == "updated") m_outcomeText = QStringLiteral("Updated agy to %1. Headroom uses it at the next reading.").arg(version) + warning;
        else if (outcome == "current") m_outcomeText = QStringLiteral("agy %1 is already the latest release.").arg(version);
        else { m_violation = true; return; }
        m_outcome = State::Succeeded;
    } else if (event == "failed") {
        const auto code = object.value("code").toString();
        m_outcome = code == "cancelled" ? State::Cancelled : State::Failed;
        m_outcomeText = code == "cancelled" ? QStringLiteral("Installation cancelled. Nothing was changed.") : failureText(code);
    }
}

void ToolInstallService::finish() {
    if (!m_process || !running()) return;
    m_watchdog.stop(); m_grace.stop();
    auto process = m_process; m_process = nullptr;
    process->disconnect(this);
    if (!m_violation) {
        m_buffer += process->readAllStandardOutput();
        qsizetype end;
        while (!m_violation && (end = m_buffer.indexOf('\n')) >= 0) {
            const auto line = m_buffer.first(end);
            m_buffer.remove(0, end + 1);
            acceptLine(line);
        }
        // Every protocol line ends with a newline.
        if (!m_buffer.isEmpty()) m_violation = true;
    }
    m_buffer.clear();
    if (process->state() != QProcess::NotRunning) process->kill();
    process->deleteLater();
    if (m_outcome && !m_violation) {
        enter(*m_outcome);
        m_status = m_outcomeText;
    } else {
        enter(State::Unconfirmed);
        m_status = QStringLiteral("The installer stopped before reporting a result, so the outcome is unknown. Headroom is checking whether agy is installed.");
    }
    log(m_status);
    emit changed();
    emit finished();
}

void ToolInstallService::log(const QString &message) const {
    if (m_options.diagnostic) m_options.diagnostic(QStringLiteral("tool-install: ") + message);
}
