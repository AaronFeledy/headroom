#pragma once

#include "tls_fixture.h"
#include "usagefixture.h"
#include "providerfixture.h"
#include <QPointer>
#include <functional>

inline void sendResponse(QTcpSocket *socket, const QByteArray &body, int status = 200) {
    socket->write("HTTP/1.1 " + QByteArray::number(status) + " Fixture\r\nContent-Type: application/json\r\nContent-Length: "
        + QByteArray::number(body.size()) + "\r\nConnection: close\r\n\r\n" + body);
    socket->disconnectFromHost();
}

class ProofServer : public QSslServer {
public:
    QList<QByteArray> requests;
    QByteArray token = "synthetic-token";
    bool invalidProof = false;
    std::function<void(QTcpSocket *, const QByteArray &)> serve;
    bool holdUsage = false;
    QPointer<QTcpSocket> heldUsage;
    explicit ProofServer(bool replacement = false) {
        TlsFixture::configure(*this, replacement);
        connect(this, &QTcpServer::pendingConnectionAvailable, this, [this] {
            while (hasPendingConnections()) {
                auto socket = nextPendingConnection();
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
                const auto read = [this, socket] {
                    const auto bytes = socket->property("request").toByteArray() + socket->readAll();
                    socket->setProperty("request", bytes);
                    if (!bytes.contains("\r\n\r\n") || socket->property("handled").toBool()) return;
                    socket->setProperty("handled", true); requests.append(bytes);
                    const QUrl url(QStringLiteral("https://fixture") + QString::fromLatin1(bytes.split(' ')[1]));
                    QByteArray body;
                    if (url.path().endsWith(QStringLiteral("tls/proof"))) {
                        const auto nonce = QUrlQuery(url).queryItemValue(QStringLiteral("nonce")).toLatin1();
                        body = TlsFixture::proofJson(nonce, invalidProof ? QByteArrayLiteral("wrong-token") : token, sslConfiguration().localCertificate());
                    } else if (url.path().endsWith(QStringLiteral("/api/v1/providers"))) {
                        body = TestProviders::json(TestProviders::directory());
                    } else {
                        if (serve) { serve(socket, bytes); return; }
                        if (holdUsage && url.path().endsWith(QStringLiteral("/api/v1/usage"))) {
                            heldUsage = socket;
                            return;
                        }
                        body = TestUsage::snapshot();
                    }
                    sendResponse(socket, body);
                };
                connect(socket, &QTcpSocket::readyRead, socket, read);
                QMetaObject::invokeMethod(socket, read, Qt::QueuedConnection);
            }
        });
    }
    QString url(const QString &scheme = QStringLiteral("https")) const {
        return QStringLiteral("%1://headroom-proxy-fixture.invalid:%2/base").arg(scheme).arg(serverPort());
    }
    QList<QByteArray> usageAndProofRequests() const {
        auto result = requests;
        result.removeIf([](const auto &request) { return request.startsWith("GET /base/api/v1/providers "); });
        return result;
    }
};
