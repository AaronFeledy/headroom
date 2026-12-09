#include "controller.h"
#include "usage.h"
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QWindow>
#include <algorithm>

namespace {
constexpr int lookSpacingMs = 5 * 60 * 1000;
constexpr int maximumLookReplyBytes = 4096;
}

void Controller::watchWindowForLooks(QWindow &window, bool capture) {
    if (capture) return;
    connect(this, &Controller::providersChanged, &window, [this, &window, serial = m_snapshotSerial]() mutable {
        if (serial == m_snapshotSerial) return;
        const bool firstSnapshot = serial == 0;
        serial = m_snapshotSerial;
        // Only the first accepted snapshot can fulfil an early open. Subsequent
        // opens skipped by the request gate are never queued.
        if (firstSnapshot && window.isVisible()) requestLook();
    });
    connect(&window, &QWindow::visibleChanged, this, [this](bool visible) {
        if (visible) requestLook();
    });
}

QJsonObject Controller::usageIPCResponse(const QJsonObject &request) {
    if (request.value(QStringLiteral("look")).toBool()) requestLook();
    const auto connection = state();
    return {{"ok", true}, {"result", QJsonArray::fromVariantList(providers())},
            {"status", connection.value(QStringLiteral("status")).toString()},
            {"last_good", connection.value(QStringLiteral("lastGood")).toLongLong()}};
}

void Controller::requestLook() {
    if (m_captureMode || m_status != ConnectionStatus::Ready || remoteVerificationPending()
        || m_snapshotSerial == 0 || m_lookSnapshotGeneration != m_connectionGeneration
        || m_request != Request::None || m_recovery.isActive() || m_resetBusy
        || m_automationReply || m_credentials.busy()
        || (m_mode == QStringLiteral("local") && !m_server.isAvailable())) return;

    if (m_look.unsupported || m_look.reply || !m_look.floor.hasExpired()) return;
    if (std::none_of(m_providers.cbegin(), m_providers.cend(), [](const QVariant &provider) {
        return provider.toMap().value(QStringLiteral("provider_name")).toString() == QStringLiteral("Muse");
    })) return;

    const ServerConnection transport = m_mode == QStringLiteral("local")
        ? m_server.connection() : ServerConnection{QUrl(backendUrl()), backendToken().toUtf8(), backendCertificate()};
    auto url = Usage::endpoint(transport.url.toString());
    if (url.isEmpty() || (url.scheme() == QStringLiteral("http") && !transport.token.isEmpty())) return;
    url.setPath(url.path() + QStringLiteral("/look"));
    auto request = backendRequest(url, transport);
    request.setAttribute(QNetworkRequest::CookieLoadControlAttribute, QNetworkRequest::Manual);
    request.setAttribute(QNetworkRequest::CookieSaveControlAttribute, QNetworkRequest::Manual);
    request.setHeader(QNetworkRequest::ContentLengthHeader, 0);
    m_look.floor.setRemainingTime(lookSpacingMs, Qt::PreciseTimer);
    auto reply = transportNetwork()->post(request, QByteArray());
    m_look.reply = reply;
    const bool ssh = m_mode == QStringLiteral("ssh");
    guardReply(reply, transport, ssh ? 27000 : 12000, maximumLookReplyBytes);
    connect(reply, &QNetworkReply::finished, this, [this, reply, generation = m_connectionGeneration, ssh] {
        reply->deleteLater();
        if (generation != m_connectionGeneration) return;
        m_look.reply.clear();
        const int status = reply->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
        if (status == 404 || status == 405) m_look.unsupported = true;
        if (ssh && status == 400 && reply->isOpen() && reply->bytesAvailable() <= maximumLookReplyBytes) {
            const auto error = QJsonDocument::fromJson(reply->readAll()).object().value(QStringLiteral("error"));
            if (error.toString() == QStringLiteral("invalid request")) m_look.unsupported = true;
        }
    });
}

void Controller::cancelLook() {
    const auto reply = m_look.reply;
    m_look = {};
    if (!reply) return;
    disconnect(reply, nullptr, this, nullptr);
    reply->abort();
    reply->deleteLater();
}
