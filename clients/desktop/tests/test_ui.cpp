#include "usagefixture.h"
#include "richusagefixture.h"
#include "controller.h"
#include "usage.h"
#include "startup.h"
#include "appinfo.h"
#include "popup.h"
#include "updateservice.h"
#include "remoteupdate.h"
#include "toolinstall.h"
#include "palette.h"
#include "scripted_backend.h"
#include "providerfixture.h"
#include "http_assertions.h"
#include <QApplication>
#include <QClipboard>
#include <QQmlApplicationEngine>
#include <QQmlContext>
#include <QQmlComponent>
#include <QQmlProperty>
#include <QQmlExpression>
#include <QMovie>
#include <QContextMenuEvent>
#include <QQuickWindow>
#include <QQuickStyle>
#include <QScopeGuard>
#include <QQuickItem>
#include <QRegularExpression>
#include <QDesktopServices>
#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>
#include <QTemporaryDir>
#include <QElapsedTimer>
#include <QtTest>
#include "statemachine_assertions.h"
#include <QAccessible>
#include <cmath>
#include <cstring>

QQuickItem *findItem(QQuickItem *root, const QString &name) {
    if (root->objectName() == name) return root;
    for (auto child : root->childItems()) if (auto found = findItem(child, name)) return found;
    return nullptr;
}
QStringList accessibleActions(QQuickItem *item) {
    auto *iface = QAccessible::queryAccessibleInterface(item);
    if (!iface) return {};
    auto *actions = iface->actionInterface();
    return actions ? actions->actionNames() : QStringList{};
}
void escapeFocusedItem(QQuickItem *item) {
    QVERIFY(item);
    auto *window = item->window();
    QVERIFY(window);
    item->forceActiveFocus();
    QTRY_COMPARE(window->activeFocusItem(), item);
    QTest::keyClick(window, Qt::Key_Escape);
}
class UrlCapture : public QObject {
    Q_OBJECT
public:
    QList<QUrl> urls;
public slots:
    void capture(const QUrl &url) { urls.append(url); }
};
QJsonObject patchedDirectory(QJsonObject directory, const QString &id, const QJsonObject &patch) {
    auto entries = directory["providers"].toArray();
    for (qsizetype i = 0; i < entries.size(); ++i) {
        auto entry = entries[i].toObject();
        if (entry["id"] != id) continue;
        for (auto it = patch.begin(); it != patch.end(); ++it) entry[it.key()] = it.value();
        entries[i] = entry;
    }
    directory["providers"] = entries;
    return directory;
}
// Loopback usage server that also answers the provider routes. A PUT body
// arrives after its headers, so each request waits for its Content-Length.
class ProviderBackend : public QTcpServer {
public:
    struct Edit { QString id; QJsonObject body; };
    QJsonObject directory = TestProviders::directory();
    QByteArray usage = TestUsage::snapshot();
    int directoryStatus = 200;
    // Error body. While set, every PUT is answered 409 with it; a directory
    // read carries it when directoryStatus isn't 200.
    QJsonObject refusal;
    QString saved = QStringLiteral("confirmed");
    bool hold = false, holdDirectory = false;
    QList<Edit> edits;
    int directoryReads = 0, refreshes = 0;

    ProviderBackend() {
        connect(this, &QTcpServer::newConnection, this, [this] {
            while (auto socket = nextPendingConnection()) {
                connect(socket, &QTcpSocket::disconnected, socket, &QObject::deleteLater);
                connect(socket, &QTcpSocket::readyRead, socket, [this, socket] { receive(socket); });
            }
        });
    }
    QString url() const { return QStringLiteral("http://127.0.0.1:%1").arg(serverPort()); }
    void setEntry(const QString &id, const QJsonObject &patch) { directory = patchedDirectory(directory, id, patch); }
    // Answers the PUT that `hold` kept open.
    void release() {
        hold = false;
        if (m_held) answer(m_held, edits.last());
    }
    bool directoryHeld() const { return m_heldDirectory; }
    // Answers the read that `holdDirectory` kept open, with the directory as it is now.
    void releaseDirectory() {
        holdDirectory = false;
        if (m_heldDirectory) sendDirectory(m_heldDirectory);
    }
private:
    void receive(QTcpSocket *socket) {
        const QByteArray request = socket->property("request").toByteArray() + socket->readAll();
        socket->setProperty("request", request);
        const auto bodyAt = request.indexOf("\r\n\r\n") + 4;
        if (bodyAt < 4 || socket->property("handled").toBool()) return;
        static const QRegularExpression length(QStringLiteral("\r\ncontent-length: (\\d+)\r\n"),
                                               QRegularExpression::CaseInsensitiveOption);
        if (request.size() - bodyAt < length.match(QString::fromLatin1(request.first(bodyAt))).captured(1).toInt()) return;
        socket->setProperty("handled", true);
        const auto line = request.first(request.indexOf("\r\n")).split(' ');
        const QString path = QString::fromLatin1(line.value(1));
        if (line.value(0) == "GET" && path == QStringLiteral("/api/v1/usage")) send(socket, 200, usage);
        else if (line.value(0) == "GET" && path == QStringLiteral("/api/v1/health"))
            send(socket, 200, R"({"status":"ok","version":"fixture","providers":[]})");
        else if (line.value(0) == "POST" && path == QStringLiteral("/api/v1/usage/refresh")) {
            ++refreshes;
            send(socket, 202, R"({"status":"accepted"})");
        } else if (line.value(0) == "GET" && path == QStringLiteral("/api/v1/providers")) {
            ++directoryReads;
            if (holdDirectory) m_heldDirectory = socket;
            else sendDirectory(socket);
        } else if (line.value(0) == "PUT" && path.startsWith(QStringLiteral("/api/v1/providers/")) && path.endsWith(QStringLiteral("/enabled"))) {
            edits.append({path.section('/', 4, 4), QJsonDocument::fromJson(request.sliced(bodyAt)).object()});
            if (hold) m_held = socket;
            else answer(socket, edits.last());
        } else send(socket, 404, "{}");
    }
    void answer(QTcpSocket *socket, const Edit &edit) {
        if (!refusal.isEmpty()) {
            // The real server remembers a failed save until one succeeds.
            if (refusal.value("code").toString() == QLatin1String("config_unwritable")) setEntry(edit.id, {{"locked_by", "config_unwritable"}});
            return send(socket, 409, TestProviders::json(refusal));
        }
        setEntry(edit.id, {{"enabled", edit.body["enabled"]}, {"locked_by", QJsonValue::Null}});
        QJsonValue provider;
        for (const auto &value : directory["providers"].toArray()) if (value.toObject()["id"] == edit.id) provider = value;
        send(socket, 200, TestProviders::json({{"provider", provider}, {"changed", true}, {"config_saved", saved}}));
    }
    void sendDirectory(QTcpSocket *socket) {
        send(socket, directoryStatus, TestProviders::json(directoryStatus == 200 ? directory : refusal));
    }
    static void send(QTcpSocket *socket, int status, const QByteArray &body) {
        socket->write(httpResponse(status, body));
        socket->disconnectFromHost();
    }
    QPointer<QTcpSocket> m_held, m_heldDirectory;
};
class UiTest : public QObject {
    Q_OBJECT
private slots:
    void init() {
        failOnStateMachineWarning();
    }
    void accountCardShowsReadOnlyBankedCount() {
        QTemporaryDir dir;
        const auto samples = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        auto extra = samples[0].toObject();
        extra["provider_name"] = "Claude (Work)";
        extra["provider_type"] = "Claude";
        extra["account"] = QJsonObject{{"id", "work"}, {"label", "Work"}};
        extra["rate_limit_reset_credits"] = QJsonObject{{"available_count", 2},
            {"account_fingerprint", QString(64, 'a')}, {"usable_now", true}};
        auto buckets = extra["buckets"].toArray();
        for (int i = 0; i < buckets.size(); ++i) {
            auto bucket = buckets[i].toObject(); bucket["utilization"] = 100; buckets[i] = bucket;
        }
        extra["buckets"] = buckets;
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(QJsonArray{extra, samples[1]}).toJson());
        controller.refresh();
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860); window->show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_VERIFY(findItem(window->contentItem(), "providerCard_Claude (Work)"));
        const auto capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!capture.isEmpty()) {
            QVERIFY(QDir().mkpath(capture));
            for (const auto &size : {QSize(460, 860), QSize(900, 860)}) {
                QSignalSpy frame(window, &QQuickWindow::frameSwapped);
                window->resize(size); window->requestUpdate();
                QVERIFY(frame.wait(2000));
                QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("account-%1.png").arg(size.width()))));
            }
        }
        auto icon = findItem(window->contentItem(), "providerIcon_Claude (Work)"); QVERIFY(icon);
        QVERIFY(icon->isVisible());
        QCOMPARE(icon->property("source").toUrl(), QUrl("qrc:/provider-icons/claude.svg"));
        auto count = findItem(window->contentItem(), "bankedResets_Claude (Work)"); QVERIFY(count);
        QVERIFY(count->isVisible());
        QCOMPARE(count->property("text").toString(), "2 resets");
        QVERIFY(!count->activeFocusOnTab());
        QVERIFY(!count->property("font").value<QFont>().underline());
        QQmlExpression role(qmlContext(count), count, "Accessible.role");
        QCOMPARE(role.evaluate().toInt(), int(QAccessible::StaticText));
        QVERIFY(!role.hasError());
        QQmlExpression description(qmlContext(count), count, "Accessible.description");
        QVERIFY(description.evaluate().toString().isEmpty());
        QVERIFY(!description.hasError());
        auto button = findItem(window->contentItem(), "useBankedReset_Claude (Work)"); QVERIFY(button);
        QVERIFY(!button->isVisible());
        auto card = findItem(window->contentItem(), "providerCard_Claude (Work)"); QVERIFY(card);
        QVERIFY(card->property("usageUrl").toString().isEmpty());
        auto defaultCount = findItem(window->contentItem(), "bankedResets_Codex"); QVERIFY(defaultCount);
        QQmlExpression defaultRole(qmlContext(defaultCount), defaultCount, "Accessible.role");
        QCOMPARE(defaultRole.evaluate().toInt(), int(QAccessible::Link));
        QVERIFY(!defaultRole.hasError());
        QVERIFY(defaultCount->activeFocusOnTab());
        UrlCapture urls;
        QDesktopServices::setUrlHandler("https", &urls, "capture");
        const bool invoked = QMetaObject::invokeMethod(count, "openUsage");
        QDesktopServices::unsetUrlHandler("https");
        QVERIFY(invoked); QVERIFY(urls.urls.isEmpty());
        // The additive breakdown still belongs to a read-only account row:
        // counts are shown, and no reset action is added.
        auto withKinds = extra;
        withKinds["rate_limit_reset_credits"] = QJsonObject{{"available_count", 3},
            {"account_fingerprint", QString(64, 'a')}, {"usable_now", true},
            {"kinds", QJsonArray{
                TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly", "weekly_fable"}),
                TestUsage::claudeResetKind("fable", "Fable reset", 2, true, {"weekly_fable"}, true)}}};
        controller.replaceSnapshot(QJsonDocument(QJsonArray{withKinds, samples[1]}).toJson());
        auto kindCount = findItem(window->contentItem(), "bankedResets_Claude (Work)"); QVERIFY(kindCount);
        QTRY_COMPARE(kindCount->property("text").toString(), QString("3 resets"));
        auto kindButton = findItem(window->contentItem(), "useBankedReset_Claude (Work)"); QVERIFY(kindButton);
        QVERIFY(!kindButton->isVisible());
        QVERIFY(!kindCount->activeFocusOnTab());
    }
    void usageHistoryChart() {
        QTemporaryDir dir;
        auto rows = QJsonDocument::fromJson(weeklyPayload(35, 15)).array();
        auto row = rows[0].toObject();
        auto buckets = row["buckets"].toArray();
        auto weekly = buckets[1].toObject();
        const auto end = QDateTime::fromString(weekly["resets_at"].toString(), Qt::ISODate).toSecsSinceEpoch();
        weekly["history"] = QJsonObject{{"start", end - 7 * 86400}, {"end", end}, {"run_out_at", end - 4 * 86400},
            {"points", QJsonArray{QJsonArray{end - 600000, 3}, QJsonArray{end - 560000, 15}, QJsonArray{end - 518400, 35}}}};
        buckets[1] = weekly; row["buckets"] = buckets; rows[0] = row;
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(rows).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(460, 800); window->show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 2);
        auto toggle = findItem(window->contentItem(), "usageDetailsToggle_Claude");
        QVERIFY(toggle && toggle->isVisible());
        toggle->forceActiveFocus(); QTest::keyClick(window, Qt::Key_Space);
        QTRY_VERIFY(findItem(window->contentItem(), "usageChart_Claude_weekly"));
        auto chart = findItem(window->contentItem(), "usageChart_Claude_weekly");
        QTRY_VERIFY(chart->width() > 100);
        QVERIFY(chart->property("forecast").toString().contains("Estimated limit"));
        controller.replaceSnapshot(weeklyPayload(35, 15));
        QTRY_VERIFY(!findItem(window->contentItem(), "usageChart_Claude_weekly"));
    }
    void richReadOnlyDetails() {
        QTemporaryDir dir;
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::richSnapshot());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(460, 800); window->show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 2);
        for (const auto &name : {"Cursor", "Grok"}) {
            auto card = findItem(window->contentItem(), "providerCard_" + QString(name)); QVERIFY(card);
            QVERIFY(!card->property("hasResetCount").toBool());
            QVERIFY(card->property("usageUrl").toString().isEmpty());
            auto details = findItem(window->contentItem(), "usageDetails_" + QString(name)); QVERIFY(details);
            QVERIFY(details->isVisible());
            auto toggle = findItem(window->contentItem(), "usageDetailsToggle_" + QString(name)); QVERIFY(toggle);
            QVERIFY(!details->property("expanded").toBool());
            toggle->forceActiveFocus(); QTest::keyClick(window, Qt::Key_Space);
            QTRY_VERIFY(details->property("expanded").toBool());
            QVERIFY(findItem(window->contentItem(), "usageDetail_" + QString(name) + "_0"));
            QTest::keyClick(window, Qt::Key_Space);
            QTRY_VERIFY(!details->property("expanded").toBool());
        }
        auto scroll = findItem(window->contentItem(), "meterScroll"); QVERIFY(scroll);
        auto flick = scroll->property("contentItem").value<QQuickItem *>(); QVERIFY(flick);
        const auto capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        for (const auto &state : {QString("ok"), QString("stale")}) {
            controller.replaceSnapshot(TestUsage::richSnapshot(state));
            for (bool expanded : {false, true}) {
            for (const auto &name : {QString("Cursor"), QString("Grok")})
                findItem(window->contentItem(), "usageDetails_" + name)->setProperty("expanded", expanded);
            for (const auto &size : {QSize(460, 800), QSize(630, 800), QSize(900, 860), QSize(1180, 800)}) {
                window->resize(size); flick->setProperty("contentY", 0); QTest::qWait(100);
                for (const auto &name : {"Cursor", "Grok"}) {
                    auto card = findItem(window->contentItem(), "providerCard_" + QString(name)); QVERIFY(card);
                    QVERIFY(card->width() <= scroll->width());
                    auto details = findItem(window->contentItem(), "usageDetails_" + QString(name)); QVERIFY(details);
                    QVERIFY(details->width() > 0); QVERIFY(details->width() <= card->width());
                }
                if (!capture.isEmpty()) {
                    QDir().mkpath(capture);
                    const auto prefix = QString("rich-%1-%2%3").arg(state).arg(size.width()).arg(expanded ? "-expanded" : "");
                    QVERIFY(window->grabWindow().save(QDir(capture).filePath(prefix + "-top.png")));
                    const double end = qMax(0.0, flick->property("contentHeight").toDouble() - flick->height());
                    int frame = 1;
                    for (double y = qMax(1.0, flick->height() * 0.8); y < end; y += flick->height() * 0.8) {
                        flick->setProperty("contentY", y); QTest::qWait(50);
                        QVERIFY(window->grabWindow().save(QDir(capture).filePath(prefix + QString("-scroll-%1.png").arg(frame++))));
                    }
                    flick->setProperty("contentY", end); QTest::qWait(50);
                    QVERIFY(window->grabWindow().save(QDir(capture).filePath(prefix + "-end.png")));
                }
            }
            }
        }
        auto summaryOnly = QJsonDocument::fromJson(TestUsage::richSnapshot()).array();
        auto cursor = summaryOnly[0].toObject();
        cursor["usage_details"] = QJsonObject{{"quotas", QJsonArray{QJsonObject{{"state", "ok"}, {"bucket_id", "weekly_grok_bot"},
            {"has_available_usage", QJsonValue::Null}, {"scope", QJsonObject{{"shared_pool", true}}}}}}};
        summaryOnly[0] = cursor;
        controller.replaceSnapshot(QJsonDocument(summaryOnly).toJson());
        QTest::qWait(50);
        for (const auto &value : controller.providers()) {
            const auto provider = value.toMap(); if (provider["provider_name"] != "Cursor") continue;
            QVERIFY(controller.detailRows(provider).isEmpty()); QCOMPARE(controller.detailSummary(provider).size(), 1);
        }
        QTRY_VERIFY(findItem(window->contentItem(), "usageDetails_Cursor")->isVisible());
        QVERIFY(!findItem(window->contentItem(), "usageDetailsToggle_Cursor")->isVisible());
        auto payload = QJsonDocument::fromJson(TestUsage::richSnapshot()).array();
        auto p = payload[0].toObject(); auto bs = p["buckets"].toArray();
        auto b = bs[0].toObject(); b["measurement"] = "status"; b["utilization"] = 100; bs[0] = b;
        b = bs[1].toObject(); b["measurement"] = "unrecognized"; b["utilization"] = 100; bs[1] = b;
        b = bs[3].toObject(); b["measurement"] = "percent"; b["utilization"] = 0; bs[3] = b;
        p["buckets"] = bs; payload[0] = p;
        controller.replaceSnapshot(QJsonDocument(payload).toJson());
        QTest::qWait(50);
        QVERIFY(!findItem(window->contentItem(), "usageGraph_Cursor_weekly")->isVisible());
        QVERIFY(!findItem(window->contentItem(), "usageGraph_Cursor_api")->isVisible());
        QVERIFY(findItem(window->contentItem(), "usageGraph_Cursor_on_demand")->isVisible());
        QCOMPARE(findItem(window->contentItem(), "meterPercent_Cursor_on_demand")->property("text").toString(), QString("0%"));
        QCOMPARE(controller.concern("Cursor", controller.providers()[0].toMap()["buckets"].toList()[0].toMap())["severity"].toInt(), 0);
    }
    void qt612ActionsAndContextMenus() {
        QTemporaryDir dir;
        const auto samples = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(QJsonArray{samples[0], samples[2]}).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        TrayPopup popup(window, true);
        window->resize(900, 800); popup.show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 2);
        auto refreshAction = window->findChild<QObject *>("refreshAction"); QVERIFY(refreshAction);
        auto settingsAction = window->findChild<QObject *>("settingsAction"); QVERIFY(settingsAction);
        auto quitAction = window->findChild<QObject *>("quitAction"); QVERIFY(quitAction);
        QCOMPARE(refreshAction->property("shortcut").toString(), QString("Ctrl+R"));
        QCOMPARE(settingsAction->property("shortcut").toString(), QString("Ctrl+,"));
        QCOMPARE(quitAction->property("shortcut").toString(), QString("Ctrl+Q"));
        auto refresh = findItem(window->contentItem(), "refreshButton"); QVERIFY(refresh);
        auto settings = findItem(window->contentItem(), "settingsButton"); QVERIFY(settings);
        QCOMPARE(refresh->property("action").value<QObject *>(), refreshAction);
        QCOMPARE(settings->property("action").value<QObject *>(), settingsAction);
        auto dashboardMenu = window->findChild<QObject *>("dashboardMenu"); QVERIFY(dashboardMenu);
        QSignalSpy refreshed(&controller, &Controller::providersChanged);
        QTest::keyClick(window, Qt::Key_R, Qt::ControlModifier);
        QTRY_COMPARE(refreshed.size(), 1);
        QVERIFY(!dashboardMenu->property("opened").toBool());
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QTest::keyClick(window, Qt::Key_Comma, Qt::ControlModifier);
        QTRY_VERIFY(panel->property("opened").toBool());
        auto token = findItem(window->contentItem(), "bearerToken"); QVERIFY(token);
        // A synthetic string only; never copy or log a real saved bearer token.
        QVERIFY(token->setProperty("text", "synthetic-token"));
        QVERIFY(QMetaObject::invokeMethod(token, "selectAll"));
        const auto tokenMenu = QQmlProperty::read(token, "ContextMenu.menu", qmlContext(token));
        QVERIFY(tokenMenu.isValid());
        QVERIFY(!tokenMenu.value<QObject *>());
        QTest::keyClick(window, Qt::Key_Escape);
        QTRY_VERIFY(!panel->property("opened").toBool());
        QTRY_COMPARE(window->activeFocusItem()->objectName(), QString("escapeFocus"));
        auto header = findItem(window->contentItem(), "providerHeader_Cursor"); QVERIFY(header);
        auto cursorGlow = findItem(window->contentItem(), "trayMeterGlow_Cursor_0"); QVERIFY(cursorGlow);
        auto claudeGlow = findItem(window->contentItem(), "trayMeterGlow_Claude_0"); QVERIFY(claudeGlow);
        QTRY_VERIFY(!cursorGlow->isVisible());
        header->forceActiveFocus();
        QTest::keyClick(window, Qt::Key_Menu);
        // Offscreen has no native keyboard event translator; deliver the
        // platform context-menu event that the Menu key normally generates.
        if (QGuiApplication::platformName() == "offscreen") {
            const auto point = header->mapToScene(QPointF(header->width() / 2, header->height() / 2)).toPoint();
            QContextMenuEvent request(QContextMenuEvent::Keyboard, point, window->mapToGlobal(point));
            QCoreApplication::sendEvent(window, &request);
        }
        auto providerMenu = header->findChild<QObject *>("providerMenu_Cursor"); QVERIFY(providerMenu);
        QTRY_VERIFY(providerMenu->property("opened").toBool());
        QTest::keyClick(window, Qt::Key_Down); QTest::keyClick(window, Qt::Key_Return);
        QTRY_COMPARE(controller.primary(), QString("Cursor"));
        QTRY_VERIFY(findItem(window->contentItem(), "trayMeterGlow_Cursor_0"));
        QTRY_VERIFY(findItem(window->contentItem(), "trayMeterGlow_Cursor_0")->isVisible());
        QTRY_VERIFY(findItem(window->contentItem(), "trayMeterGlow_Claude_0"));
        QTRY_VERIFY(!findItem(window->contentItem(), "trayMeterGlow_Claude_0")->isVisible());
        QTest::mouseClick(window, Qt::RightButton, Qt::NoModifier, QPoint(5, 80));
        QTRY_VERIFY(dashboardMenu->property("opened").toBool());
        QCOMPARE(dashboardMenu->property("separatorsCollapsible").toBool(), true);
        QCOMPARE(QQmlExpression(qmlContext(window), window, "dashboardMenu.itemAt(0).contentItem.color")
            .evaluate().value<QColor>(), QColor("#f8f8f2"));
        const auto capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!capture.isEmpty()) {
            QDir().mkpath(capture); QTest::qWait(100);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath("qt612-dashboard-menu.png")));
        }
        QTest::keyClick(window, Qt::Key_Escape);
        QTRY_VERIFY(!dashboardMenu->property("opened").toBool());
        QTRY_COMPARE(window->activeFocusItem()->objectName(), QString("escapeFocus"));
        refreshed.clear(); QTest::keyClick(window, Qt::Key_R, Qt::ControlModifier);
        QTRY_COMPARE(refreshed.size(), 1);
        // QML engine emits quit without terminating this Qt Test process.
        QSignalSpy quit(&engine, &QQmlEngine::quit);
        QTest::keyClick(window, Qt::Key_Q, Qt::ControlModifier);
        QTRY_COMPARE(quit.size(), 1);
    }
    void qt612MotionAndAnimatedSvg_data() {
        QTest::addColumn<bool>("reduced");
        QTest::newRow("normal-motion") << false;
        QTest::newRow("reduced-motion") << true;
    }
    void qt612MotionAndAnimatedSvg() {
        QFETCH(bool, reduced);
        QTemporaryDir dir;
        const auto sample = QJsonDocument::fromJson(TestUsage::snapshot()).array()[0].toObject();
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(QJsonArray{sample}).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", false);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        auto theme = QQmlExpression(qmlContext(window), window, "Theme").evaluate().value<QObject *>(); QVERIFY(theme);
        QVERIFY(theme->setProperty("reducedMotionOverride", reduced));
        QTRY_COMPARE(theme->property("reducedMotion").toBool(), reduced);
        window->resize(539, 600); window->show(); window->requestActivate();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 1);
        auto meter = findItem(window->contentItem(), "meter_Claude_session"); QVERIFY(meter);
        auto fill = findItem(window->contentItem(), "meterFill_Claude_session"); QVERIFY(fill);
        auto behavior = fill->findChild<QObject *>("meterFillBehavior_Claude_session"); QVERIFY(behavior);
        QCOMPARE(behavior->property("enabled").toBool(), !reduced);
        auto refresh = findItem(window->contentItem(), "refreshButton"); QVERIFY(refresh);
        auto colorBehavior = refresh->findChild<QObject *>("buttonColorBehavior"); QVERIFY(colorBehavior);
        QCOMPARE(colorBehavior->property("enabled").toBool(), !reduced);
        auto bucket = meter->property("bucket").toMap(); bucket["utilization"] = 75.0;
        QVERIFY(meter->setProperty("bucket", bucket));
        if (reduced) QCOMPARE(fill->width(), fill->parentItem()->width() * 0.75);
        QTRY_COMPARE(fill->width(), fill->parentItem()->width() * 0.75);
        auto highlight = findItem(window->contentItem(), "notificationHighlight_meter_Claude_session"); QVERIFY(highlight);
        auto pulse = highlight->findChild<QObject *>("notificationPulse"); QVERIFY(pulse);
        QCOMPARE(pulse->property("loops").toInt(), reduced ? 1 : 2);
        QVERIFY(QMetaObject::invokeMethod(highlight, "flash"));
        QTRY_VERIFY(highlight->property("flashing").toBool());
        if (reduced) {
            QTest::qWait(100); QCOMPARE(highlight->opacity(), 1.0);
            QTRY_VERIFY_WITH_TIMEOUT(!highlight->property("flashing").toBool(), 800);
        }
        QVERIFY(QMovie::supportedFormats().contains("svg"));
        QMovie svg(QString(SOURCE_DIR) + "/qml/loading.svg");
        QVERIFY(svg.isValid()); QVERIFY(svg.jumpToFrame(0));
        const auto firstFrame = svg.currentImage();
        QVERIFY(svg.jumpToFrame(10)); QVERIFY(svg.currentImage() != firstFrame);
        auto state = controller.state(); state["loading"] = true;
        QVERIFY(window->setProperty("state", state));
        auto indicator = findItem(window->contentItem(), "refreshIndicator"); QVERIFY(indicator);
        QTRY_VERIFY(indicator->isVisible()); QTRY_COMPARE(indicator->property("status").toInt(), 1); // Image.Ready
        QCOMPARE(indicator->property("playing").toBool(), !reduced);
        const int initialFrame = indicator->property("currentFrame").toInt();
        if (reduced) { QTest::qWait(150); QCOMPARE(indicator->property("currentFrame").toInt(), initialFrame); }
        else QTRY_VERIFY(indicator->property("currentFrame").toInt() != initialFrame);
        auto capture = [&](const QString &name) {
            const auto path = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
            if (!path.isEmpty()) { QDir().mkpath(path); QVERIFY(window->grabWindow().save(QDir(path).filePath(name))); }
        };
        capture(reduced ? "qt612-loading-reduced.png" : "qt612-loading.png");
        engine.rootContext()->setContextProperty("captureMode", true);
        QTRY_VERIFY(!indicator->property("playing").toBool());
        QCOMPARE(behavior->property("enabled").toBool(), false);
        QCOMPARE(colorBehavior->property("enabled").toBool(), false);
        engine.rootContext()->setContextProperty("captureMode", false);
        // Fixture-only state injection: never start a backend for these captures.
        QVERIFY(window->setProperty("providers", QVariantList{}));
        state["status"] = "connecting"; state["message"] = "Preparing the local usage server…";
        QVERIFY(window->setProperty("state", state));
        auto connecting = findItem(window->contentItem(), "connectingIndicator"); QVERIFY(connecting);
        QTRY_VERIFY(connecting->isVisible()); QTRY_COMPARE(connecting->property("status").toInt(), 1);
        QCOMPARE(connecting->property("playing").toBool(), !reduced);
        capture(reduced ? "qt612-connecting-reduced.png" : "qt612-connecting.png");
        engine.rootContext()->setContextProperty("captureMode", true);
        QTRY_VERIFY(!indicator->property("playing").toBool());
        QTRY_VERIFY(!connecting->property("playing").toBool());
    }
    void statusSharesPaceRowWhenItFits_data() {
        QTest::addColumn<int>("width");
        QTest::newRow("compact") << 460;
        QTest::newRow("wide") << 1180;
    }
    void statusSharesPaceRowWhenItFits() {
        QFETCH(int, width);
        QTemporaryDir dir;
        auto cursor = QJsonDocument::fromJson(TestUsage::snapshot()).array()[2].toObject();
        cursor["buckets"] = QJsonArray{cursor["buckets"].toArray()[1]};
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(QJsonArray{cursor}).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(width, 800); window->setProperty("filter", "Cursor"); window->show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 1);
        auto meter = findItem(window->contentItem(), "meter_Cursor_api"); QVERIFY(meter);
        auto pace = findItem(meter, "paceLabel_Cursor_api"); QVERIFY(pace);
        auto status = findItem(meter, "meterStatus_Cursor_api"); QVERIFY(status);
        auto reset = findItem(meter, "meterReset_Cursor_api"); QVERIFY(reset);
        QTRY_VERIFY(status->isVisible());
        QTRY_VERIFY(std::abs(status->mapToScene(QPointF()).y() - pace->mapToScene(QPointF()).y()) < 1);
        QTRY_VERIFY(status->mapToScene(QPointF()).x() >= pace->mapToScene(QPointF()).x() + pace->width());
        const auto originalBucket = meter->property("bucket").toMap();
        auto bucket = originalBucket;
        const QSizeF originalSize = meter->size();
        bucket["detail_text"] = "Plan-wide amounts reported by Cursor:\nIncluded usage: $150\nBonus usage: $25\nPlan remaining: $250";
        QVERIFY(meter->setProperty("bucket", bucket));
        QCOMPARE(meter->size(), originalSize);
        auto tooltip = status->findChild<QObject *>("meterBillingTooltip_Cursor_api"); QVERIFY(tooltip);
        QVERIFY(tooltip->property("text").toString().contains("Included usage: $150"));
        QVERIFY(tooltip->property("text").toString().contains("Resets:"));
        QTest::mouseMove(window, status->mapToScene(QPointF(status->width()/2, status->height()/2)).toPoint());
        QTRY_VERIFY(tooltip->property("visible").toBool());
        QVERIFY(tooltip->property("width").toReal() <= window->width() - 32);
        QCOMPARE(meter->size(), originalSize);
        const auto tooltipCapture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!tooltipCapture.isEmpty()) {
            QDir().mkpath(tooltipCapture);
            QTest::qWait(200);
            QVERIFY(window->grabWindow().save(QDir(tooltipCapture).filePath(QString("cursor-billing-tooltip-%1.png").arg(width))));
        }
        QTest::mouseMove(window, QPoint(1,1));
        QTRY_VERIFY(!tooltip->property("visible").toBool());
        bucket["status_text"] = QString("A deliberately long billing explanation that needs to wrap below the pacing label. ").repeated(3);
        QVERIFY(meter->setProperty("bucket", bucket));
        QTRY_VERIFY(status->mapToScene(QPointF()).y() >= pace->mapToScene(QPointF()).y() + pace->height());
        QTRY_VERIFY(status->height() > pace->height());
        QTRY_VERIFY(status->mapToItem(meter, QPointF()).x() + status->width() <= meter->width() + 1);
        bucket["status_text"] = "   ";
        QVERIFY(meter->setProperty("bucket", bucket));
        QTRY_VERIFY(!status->isVisible()); QTRY_VERIFY(reset->isVisible());
        QTRY_VERIFY(std::abs(reset->mapToScene(QPointF()).y() - pace->mapToScene(QPointF()).y()) < 1);
        QVERIFY(meter->setProperty("bucket", originalBucket));
        QTRY_VERIFY(status->isVisible());
        QTRY_VERIFY(std::abs(status->mapToScene(QPointF()).y() - pace->mapToScene(QPointF()).y()) < 1);
        const auto capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!capture.isEmpty()) {
            QDir().mkpath(capture);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("cursor-pool-%1.png").arg(width))));
        }
    }
    void notificationAttentionIsConsumedOnOpen_data() {
        QTest::addColumn<QSize>("size");
        QTest::newRow("minimum") << QSize(460, 420);
        QTest::newRow("compact") << QSize(460, 600);
        QTest::newRow("wide") << QSize(1180, 940);
    }
    void notificationAttentionIsConsumedOnOpen() {
        QFETCH(QSize, size);
        QTemporaryDir dir;
        ControllerFixture controller(dir.filePath("settings.json"));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo;
        UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QVERIFY(window);
        window->resize(size);
        QTRY_COMPARE(controller.providers().size(), 4);
        controller.notifications()->present(); controller.notifications()->endPresentation();
        window->setProperty("filter", "Claude");
        window->show(); window->requestActivate();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        auto scroll = findItem(window->contentItem(), "meterScroll"); QVERIFY(scroll);
        auto flick = scroll->property("contentItem").value<QQuickItem *>(); QVERIFY(flick);
        auto footer = findItem(window->contentItem(), "stickyFooter"); QVERIFY(footer);
        auto card = findItem(window->contentItem(), "providerCard_Claude"); QVERIFY(card);
        QTest::qWait(100);
        const auto footerRect = QRectF(footer->position(), footer->size());
        const auto cardRect = QRectF(card->mapToScene(QPointF()), card->size());
        const auto viewportSize = scroll->size();
        window->hide();
        controller.notifications()->post("meter_Claude_session", "Claude · Session · Warning", "Another synthetic warning", 2);
        controller.notifications()->post("meter_Cursor_api", "Cursor · Other Models · Warning", "Synthetic usage warning", 2);
        QCOMPARE(controller.notifications()->unreadCount(), 2);
        QTest::qWait(80);
        QCOMPARE(controller.notifications()->unreadCount(), 2);
        window->show(); window->requestActivate();
        QTRY_COMPARE(controller.notifications()->unreadCount(), 0);
        QCOMPARE(window->property("filter").toString(), "Claude");
        auto highlight = findItem(window->contentItem(), "notificationHighlight_meter_Claude_session");
        QVERIFY(highlight); QTRY_VERIFY(highlight->property("flashing").toBool());
        QCOMPARE(flick->property("contentY").toDouble(), 0.0);
        QCOMPARE(QRectF(footer->position(), footer->size()), footerRect);
        QCOMPARE(QRectF(card->mapToScene(QPointF()), card->size()), cardRect);
        QCOMPARE(scroll->size(), viewportSize);
        QVERIFY(!findItem(window->contentItem(), "notificationSummary"));
        QVERIFY(!findItem(window->contentItem(), "notificationSummaryLink"));
        auto activity = findItem(window->contentItem(), "notificationButton"); QVERIFY(activity);
        QVERIFY(activity->property("hasActivity").toBool());
        QCOMPARE(activity->width(), 26.0);
        auto popup = window->findChild<QObject *>("notificationPopup"); QVERIFY(popup);
        QVERIFY(!popup->property("visible").toBool());
        const QString capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!capture.isEmpty()) {
            QDir().mkpath(capture); QTest::qWait(250);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("quiet-notification-%1.png").arg(size.width()))));
        }
        activity->forceActiveFocus(); QTest::keyClick(window, Qt::Key_Space);
        QTRY_VERIFY(popup->property("opened").toBool());
        QCOMPARE(QRectF(footer->position(), footer->size()), footerRect);
        QCOMPARE(QRectF(card->mapToScene(QPointF()), card->size()), cardRect);
        QCOMPARE(scroll->size(), viewportSize);
        QVERIFY(popup->property("x").toDouble() >= 0);
        QVERIFY(popup->property("y").toDouble() >= 0);
        QVERIFY(popup->property("y").toDouble() + popup->property("height").toDouble() <= footer->y());
        if (!capture.isEmpty()) {
            QTest::qWait(150);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("quiet-activity-%1.png").arg(size.width()))));
        }
        auto event = findItem(window->contentItem(), "notificationEvent_meter_Cursor_api"); QVERIFY(event);
        QSignalSpy popupFrame(window, &QQuickWindow::frameSwapped);
        window->update(); QTRY_VERIFY(!popupFrame.isEmpty());
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier, event->mapToScene(QPointF(event->width()/2, event->height()/2)).toPoint());
        QTRY_VERIFY(!popup->property("visible").toBool());
        QTRY_COMPARE(window->property("filter").toString(), "All providers");
        auto cursor = findItem(window->contentItem(), "notificationHighlight_meter_Cursor_api"); QVERIFY(cursor);
        QTRY_VERIFY(cursor->property("flashing").toBool());
        if (size.width() < 700) QTRY_VERIFY(flick->property("contentY").toDouble() > 0);
        const double savedScroll = flick->property("contentY").toDouble();
        window->hide();
        QVERIFY(controller.notifications()->presented().isEmpty());
        window->show(); window->requestActivate();
        QTest::qWait(100);
        QVERIFY(!cursor->property("flashing").toBool());
        QVERIFY(!activity->property("hasActivity").toBool());
        QCOMPARE(flick->property("contentY").toDouble(), savedScroll);
        // A live alert does not interrupt reading by scrolling to its target.
        controller.notifications()->post("meter_Claude_session", "Claude · Session · Critical", "Synthetic escalation", 3);
        QTRY_COMPARE(controller.notifications()->unreadCount(), 0);
        QTest::qWait(100);
        QCOMPARE(flick->property("contentY").toDouble(), savedScroll);
        auto live = findItem(window->contentItem(), "notificationHighlight_meter_Claude_session"); QVERIFY(live);
        flick->setProperty("contentY", 0);
        QTRY_VERIFY(live->property("flashing").toBool());
        auto settings = window->findChild<QObject *>("settingsPanel"); QVERIFY(settings);
        QVERIFY(QMetaObject::invokeMethod(settings, "open"));
        QTRY_VERIFY(settings->property("opened").toBool());
        controller.notifications()->post("meter_Codex_weekly", "ChatGPT · Weekly · Warning", "Synthetic warning", 2);
        QTest::qWait(80); QCOMPARE(controller.notifications()->unreadCount(), 1);
        QVERIFY(QMetaObject::invokeMethod(settings, "close"));
        QTRY_COMPARE(controller.notifications()->unreadCount(), 0);
        window->hide();
        controller.notifications()->post("meter_Gone_missing", "Removed meter", "Previous usage event", 2);
        window->show(); window->requestActivate();
        QTRY_COMPARE(controller.notifications()->unreadCount(), 0);
        QCOMPARE(controller.notifications()->presented().size(), 1);
        QVERIFY(QMetaObject::invokeMethod(popup, "open"));
        QTRY_VERIFY(popup->property("opened").toBool());
        QVERIFY(findItem(window->contentItem(), "notificationEvent_meter_Gone_missing"));
        window->hide();
    }

    void dragReordersAndDrivesTray() {
        QTemporaryDir dir;
        const auto capture = [&](const QString &name) {
            const QString requested = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
            if (!requested.isEmpty()) { QDir().mkpath(requested); return QDir(requested).filePath(name); }
            return dir.filePath(name);
        };
        CredentialServiceOptions credentialOptions; credentialOptions.enabled = false;
        ControllerFixture controller(dir.filePath("settings.json"));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo;
        UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QVERIFY(window);
        TrayPopup popup(window, true);
        popup.show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QCOMPARE(QQuickStyle::name(), QString("Basic"));
        QVERIFY(window->flags().testFlag(Qt::FramelessWindowHint));
        QVERIFY(!window->flags().testFlag(Qt::WindowMinMaxButtonsHint));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto marker = findItem(window->contentItem(), "paceMarker_Claude_session");
        auto label = findItem(window->contentItem(), "paceLabel_Claude_session");
        QVERIFY(marker); QVERIFY(marker->isVisible()); QVERIFY(label);
        QCOMPARE(marker->property("color").value<QColor>(), QColor("#f8f8f2"));
        QVERIFY(label->property("text").toString().contains("behind pace"));
        const double markerFraction = (marker->x() + marker->width() / 2) / marker->parentItem()->width();
        QVERIFY(std::abs(markerFraction - (1.0 - 8400.0 / 18000)) < 0.01);
        auto verifyNotches = [&]() {
            struct Scale { QString name; int count; double step; };
            for (const auto &scale : {Scale{"Claude_session", 4, 1.0 / 5},
                    Scale{"Claude_weekly", 6, 1.0 / 7}, Scale{"Cursor_auto", 4, 7.0 / 30}}) {
                QTRY_VERIFY_WITH_TIMEOUT(findItem(window->contentItem(), "meter_" + scale.name), 1000);
                auto scaleMeter = findItem(window->contentItem(), "meter_" + scale.name); QVERIFY(scaleMeter);
                const auto ticks = controller.notches(scale.name.section('_', 0, 0), scaleMeter->property("bucket").toMap());
                QCOMPARE(ticks.size(), scale.count);
                for (int i = 0; i < scale.count; ++i) {
                    QVERIFY(std::abs(ticks[i].toMap()["fraction"].toDouble() - scale.step * (i + 1)) < 0.000001);
                }
            }
        };
        verifyNotches();
        auto cursorLabel = findItem(window->contentItem(), "meterLabel_Cursor_auto");
        QVERIFY(cursorLabel); QCOMPARE(cursorLabel->property("text").toString(), QString("Cursor Models"));
        QVERIFY(findItem(window->contentItem(), "meter_Claude_weekly_fable"));
        QVERIFY(findItem(window->contentItem(), "meter_Cursor_weekly_grok_bot"));
        auto statusOnlyGraph = findItem(window->contentItem(), "usageGraph_Cursor_on_demand");
        QVERIFY(statusOnlyGraph); QVERIFY(!statusOnlyGraph->isVisible());
        auto statusOnlyText = findItem(window->contentItem(), "meterStatus_Cursor_on_demand");
        QVERIFY(statusOnlyText); QCOMPARE(statusOnlyText->property("text").toString(), QString("On-demand enabled"));
        auto measuredStatus = findItem(window->contentItem(), "meterStatus_Cursor_api");
        auto measuredReset = findItem(window->contentItem(), "meterReset_Cursor_api");
        QVERIFY(measuredStatus); QVERIFY(measuredStatus->isVisible()); QVERIFY(measuredReset); QVERIFY(!measuredReset->isVisible());
        QVERIFY(!findItem(window->contentItem(), "meter_Grok_session"));
        const auto claudeCard = findItem(window->contentItem(), "providerCard_Claude");
        const auto grokCard = findItem(window->contentItem(), "providerCard_Grok");
        QVERIFY(claudeCard); QVERIFY(grokCard);
        auto hover = claudeCard->findChild<QObject *>("providerHover_Claude"); QVERIFY(hover);
        auto track = findItem(window->contentItem(), "meterTrack_Claude_session"); QVERIFY(track);
        auto fill = findItem(window->contentItem(), "meterFill_Claude_session"); QVERIFY(fill);
        const auto restingColor = claudeCard->property("color").value<QColor>();
        QTest::mouseMove(window, track->mapToScene(QPointF(track->width() / 2, 3)).toPoint());
        if (QGuiApplication::platformName() == "offscreen") QTRY_VERIFY(hover->property("hovered").toBool());
        QCOMPARE(claudeCard->property("color").value<QColor>(), restingColor);
        QVERIFY(track->property("color").value<QColor>() != restingColor);
        QCOMPARE(fill->property("color").value<QColor>(), QColor("#bd93f9"));
        QVERIFY(window->grabWindow().save(capture("headroom-hover.png")));
        auto meter = findItem(window->contentItem(), "meter_Claude_session"); QVERIFY(meter);
        const auto originalBucket = meter->property("bucket").toMap();
        const auto originalConcern = meter->property("concern").toMap();
        for (double used : {52.0, 60.0, 68.0, 80.0, 100.0}) {
            auto bucket = originalBucket; bucket["utilization"] = used;
            bucket["resets_at"] = QDateTime::currentDateTimeUtc().addSecs(9000).toString(Qt::ISODate);
            QVERIFY(meter->setProperty("bucket", bucket));
            QVERIFY(meter->setProperty("concern", Usage::concern("Claude", bucket)));
            const QColor expected(used >= 80 ? "#ff5555" : used >= 68 ? "#ffb86c" : used >= 60 ? "#f1fa8c" : "#bd93f9");
            QTRY_COMPARE(fill->property("color").value<QColor>(), expected);
            auto title = findItem(window->contentItem(), "meterLabel_Claude_session"); QVERIFY(title);
            auto severity = findItem(window->contentItem(), "meterSeverity_Claude_session"); QVERIFY(severity);
            if (severity->isVisible()) {
                QTRY_VERIFY(!title->property("truncated").toBool());
                QTRY_VERIFY(std::abs(severity->x() - title->x() - title->width() - 8) < 1);
            }
        }
        QTRY_COMPARE(fill->width(), track->width());
        QVERIFY(window->grabWindow().save(capture("headroom-critical.png")));
        QVERIFY(meter->setProperty("bucket", originalBucket));
        QVERIFY(meter->setProperty("concern", originalConcern));
        auto rows = findItem(window->contentItem(), "providerRows"); QVERIFY(rows);
        QQuickItem *previous = nullptr;
        for (const auto &name : {"Claude", "Codex", "Cursor", "Grok"}) {
            auto row = findItem(window->contentItem(), "providerCard_" + QString(name));
            QVERIFY(row); QCOMPARE(row->width(), rows->width());
            if (previous) QVERIFY(std::abs(row->y() - previous->y() - previous->height() - 12) < 1);
            previous = row;
        }
        auto chatgpt = findItem(window->contentItem(), "providerLabel_Codex");
        QVERIFY(chatgpt); QCOMPARE(chatgpt->property("text").toString(), QString("ChatGPT"));
        // Drag from a meter, rather than a dedicated handle or header.
        auto source = findItem(window->contentItem(), "meterTrack_Codex_weekly");
        QVERIFY(source);
        const QPoint from = source->mapToScene(QPointF(source->width() / 2, 3)).toPoint();
        const QPoint to = claudeCard->mapToScene(QPointF(claudeCard->width() / 2, 20)).toPoint();
        QTest::mousePress(window, Qt::LeftButton, Qt::NoModifier, from);
        for (int i = 1; i <= 20; ++i) QTest::mouseMove(window, from + (to - from) * i / 20, 15);
        QTest::mouseRelease(window, Qt::LeftButton, Qt::NoModifier, to);
        QTRY_COMPARE(controller.primary(), QString("Codex"));
        QCOMPARE(controller.providers()[0].toMap()["provider_name"].toString(), QString("Codex"));
        QVERIFY(window->grabWindow().save(capture("headroom-reordered.png")));
        // The icon and title both offer the ordering menu; meter right-clicks do not.
        auto header = findItem(window->contentItem(), "providerHeader_Codex"); QVERIFY(header);
        auto orderMenu = header->findChild<QObject *>("providerMenu_Codex"); QVERIFY(orderMenu);
        for (const auto &part : {"providerIcon_Codex", "providerLabel_Codex"}) {
            auto headerPart = findItem(window->contentItem(), part); QVERIFY(headerPart);
            QTest::mouseClick(window, Qt::RightButton, Qt::NoModifier,
                              headerPart->mapToScene(QPointF(headerPart->width() / 2, headerPart->height() / 2)).toPoint());
            QTRY_VERIFY(orderMenu->property("opened").toBool());
            QVERIFY(QMetaObject::invokeMethod(orderMenu, "close"));
            QTRY_VERIFY(!orderMenu->property("opened").toBool());
        }
        // Reordering recreates the provider delegates.
        source = findItem(window->contentItem(), "meterTrack_Codex_weekly"); QVERIFY(source);
        QTest::mouseClick(window, Qt::RightButton, Qt::NoModifier,
                          source->mapToScene(QPointF(source->width() / 2, 3)).toPoint());
        QVERIFY(!orderMenu->property("opened").toBool());
        const auto meterMenu = window->findChild<QObject *>("meterDisplayMenu"); QVERIFY(meterMenu);
        QTRY_VERIFY(meterMenu->property("opened").toBool());
        QVERIFY(QMetaObject::invokeMethod(meterMenu, "close"));
        QTRY_VERIFY(!meterMenu->property("opened").toBool());
        auto filterButton = findItem(window->contentItem(), "providerFilter"); QVERIFY(filterButton);
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier,
                          filterButton->mapToScene(QPointF(filterButton->width() / 2, filterButton->height() / 2)).toPoint());
        auto filterMenu = window->findChild<QObject *>("providerFilterMenu"); QVERIFY(filterMenu);
        QTRY_VERIFY(filterMenu->property("opened").toBool());
        QTest::qWait(200); QVERIFY(window->isVisible());
        QVERIFY(QMetaObject::invokeMethod(filterMenu, "close"));
        QVERIFY(window->setProperty("filter", QStringLiteral("All providers")));
        window->resize(420, 800);
        QTest::qWait(100);
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTest::qWait(150);
        auto save = findItem(window->contentItem(), "saveConnection"); QVERIFY(save);
        QVERIFY(save->isVisible());
        auto localMode = findItem(window->contentItem(), "localMode");
        auto remoteMode = findItem(window->contentItem(), "remoteMode");
        auto sshMode = findItem(window->contentItem(), "sshMode");
        QVERIFY(localMode); QVERIFY(remoteMode); QVERIFY(sshMode);
        const bool startsLocal = controller.settings()["mode"].toString() == QStringLiteral("local");
        QVERIFY(startsLocal);
        QCOMPARE(localMode->property("checked").toBool(), startsLocal);
        QCOMPARE(remoteMode->property("checked").toBool(), !startsLocal);
        QCOMPARE(localMode->property("text").toString(), QStringLiteral("Local"));
        QCOMPARE(sshMode->property("text").toString(), QStringLiteral("SSH · Recommended"));
        QCOMPARE(remoteMode->property("text").toString(), QStringLiteral("HTTP(S)"));
        auto connectionModeFlow = findItem(window->contentItem(), "connectionModeFlow"); QVERIFY(connectionModeFlow);
        for (auto mode : {localMode, sshMode, remoteMode}) {
            QVERIFY(mode->x() >= 0);
            QVERIFY2(mode->x() + mode->width() <= connectionModeFlow->width() + 1,
                     qPrintable(QStringLiteral("%1 exceeds the %2px connection chooser")
                         .arg(mode->property("text").toString()).arg(connectionModeFlow->width())));
        }
        QVERIFY(sshMode->y() < remoteMode->y() || (sshMode->y() == remoteMode->y() && sshMode->x() < remoteMode->x()));
        auto backendUrl = findItem(window->contentItem(), "backendUrl"); QVERIFY(backendUrl);
        auto sshUrl = findItem(window->contentItem(), "sshUrl"); QVERIFY(sshUrl);
        QVERIFY(!sshUrl->isVisible());
        QCOMPARE(backendUrl->isVisible(), !startsLocal);
        if (startsLocal) {
            QVERIFY(remoteMode->setProperty("checked", true));
            QTRY_VERIFY(!localMode->property("checked").toBool());
            QTRY_VERIFY(backendUrl->isVisible());
        }
        QVERIFY(localMode->setProperty("checked", true)); QTRY_VERIFY(!remoteMode->property("checked").toBool());
        QTRY_VERIFY(!backendUrl->isVisible());
        QVERIFY(sshMode->setProperty("checked", true));
        QTRY_VERIFY(sshUrl->isVisible()); QTRY_VERIFY(!backendUrl->isVisible());
        QVERIFY(sshUrl->setProperty("text", QStringLiteral("ssh://user@example.test:2222")));
        QVERIFY(window->grabWindow().save(capture("headroom-settings-ssh.png")));
        QVERIFY(localMode->setProperty("checked", true));
        QTRY_VERIFY(!sshUrl->isVisible());
        QVERIFY(window->grabWindow().save(capture("headroom-settings.png")));
        auto settingsScroll = window->findChild<QObject *>("settingsScroll"); QVERIFY(settingsScroll);
        auto flickable = settingsScroll->property("contentItem").value<QObject *>(); QVERIFY(flickable);
        QVERIFY(flickable->setProperty("contentY", flickable->property("contentHeight").toDouble() - flickable->property("height").toDouble()));
        QTest::qWait(100);
        QVERIFY(window->grabWindow().save(capture("headroom-settings-lower.png")));
        QVERIFY(QMetaObject::invokeMethod(panel, "saveAndConnect"));
        QTRY_VERIFY(!panel->property("opened").toBool());
        QCOMPARE(controller.settings()["interval"].toInt(), 60);
        auto diagnostics = window->findChild<QObject *>("diagnosticsPanel"); QVERIFY(diagnostics);
        QVERIFY(QMetaObject::invokeMethod(diagnostics, "open")); QTest::qWait(100);
        auto log = findItem(window->contentItem(), "diagnosticLog"); QVERIFY(log);
        QVERIFY(log->property("text").toString().contains("Usage monitor started"));
        QVERIFY(window->grabWindow().save(capture("headroom-diagnostics.png")));
        controller.clearDiagnostics(); QTRY_COMPARE(log->property("text").toString(), QString());
        QVERIFY(QMetaObject::invokeMethod(diagnostics, "close"));
        for (int width : {820, 460, 630, 460}) {
            window->resize(width, 800); QTest::qWait(100);
            QQuickItem *prior = nullptr;
            for (const auto &value : controller.providers()) {
                auto provider = value.toMap();
                auto name = provider["provider_name"].toString();
                auto row = findItem(window->contentItem(), "providerCard_" + name); QVERIFY(row);
                QTRY_COMPARE(row->width(), rows->width());
                if (prior) QVERIFY(std::abs(row->y() - prior->y() - prior->height() - 12) < 1);
                bool firstMeter = true;
                for (const auto &bucket : provider["buckets"].toList()) {
                    const auto bucketId = bucket.toMap()["id"].toString();
                    auto meter = findItem(window->contentItem(), "meter_" + name + "_" + bucketId);
                    QVERIFY(meter);
                    QCOMPARE(meter->property("accent").value<QColor>(), QColor("#bd93f9"));
                    auto title = findItem(window->contentItem(), "meterLabel_" + name + "_" + bucketId); QVERIFY(title);
                    auto severity = findItem(window->contentItem(), "meterSeverity_" + name + "_" + bucketId); QVERIFY(severity);
                    const qreal titleSpace = std::ceil(title->implicitWidth()) + 8
                        + (severity->isVisible() ? std::ceil(severity->implicitWidth()) + 8 : 0);
                    // Long labels may elide, but spare space must not be lost to rounding.
                    if (titleSpace <= title->parentItem()->width())
                        QTRY_VERIFY2(!title->property("truncated").toBool(), qPrintable(title->objectName()));
                    if (firstMeter) QCOMPARE(meter->width(), meter->parentItem()->width());
                    firstMeter = false;
                    // Native resize/layout delivery can take more than a frame.
                    // Keep the same bounds requirement while awaiting that pass.
                    QTRY_VERIFY(meter->mapToItem(row, QPointF(0, 0)).x() + meter->width() <= row->width() + 1);
                    const auto origin = meter->mapToItem(row, QPointF(0, 0));
                    const QString geometry = QString(
                        "%1/%2 at window %3: origin=(%4,%5), meter=%6x%7, row=%8x%9")
                        .arg(name, bucketId).arg(width).arg(origin.x()).arg(origin.y())
                        .arg(meter->width()).arg(meter->height()).arg(row->width()).arg(row->height());
                    QVERIFY2(origin.x() >= 0, qPrintable(geometry));
                    QVERIFY2(origin.y() >= 0, qPrintable(geometry));
                    QVERIFY2(origin.x() + meter->width() <= row->width() + 1, qPrintable(geometry));
                    QVERIFY2(origin.y() + meter->height() <= row->height() + 1, qPrintable(geometry));
                }
                prior = row;
            }
            QVERIFY(window->grabWindow().save(capture(width == 460 ? "headroom-compact.png" : "headroom-medium.png")));
        }
        // At minimum width, dragging the panel must win over the scroll view.
        // An ordinary click on the same surface must not change the order.
        auto narrowSource = findItem(window->contentItem(), "providerCard_Claude"); QVERIFY(narrowSource);
        auto narrowTarget = findItem(window->contentItem(), "providerCard_Codex"); QVERIFY(narrowTarget);
        const QPoint narrowFrom = narrowSource->mapToScene(QPointF(narrowSource->width() - 8, 12)).toPoint();
        const QPoint narrowTo = narrowTarget->mapToScene(QPointF(narrowTarget->width() / 2, 20)).toPoint();
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier, narrowFrom);
        QCOMPARE(controller.primary(), QString("Codex"));
        QTest::mousePress(window, Qt::LeftButton, Qt::NoModifier, narrowFrom);
        for (int i = 1; i <= 20; ++i) QTest::mouseMove(window, narrowFrom + (narrowTo - narrowFrom) * i / 20, 15);
        QTest::mouseRelease(window, Qt::LeftButton, Qt::NoModifier, narrowTo);
        QTRY_COMPARE(controller.primary(), QString("Claude"));
        controller.setPrimary("Codex");
        QTRY_COMPARE(controller.primary(), QString("Codex"));
        const auto connectedState = controller.state();
        const auto retainedProviders = controller.providers();
        auto disconnectedState = connectedState;
        disconnectedState["status"] = "offline"; disconnectedState["errorKind"] = "network";
        disconnectedState["message"] = "Cannot reach your backend.";
        QVERIFY(window->setProperty("state", disconnectedState));
        auto footerBorder = findItem(window->contentItem(), "footerBorder"); QVERIFY(footerBorder);
        auto placeholder = findItem(window->contentItem(), "connectionPlaceholder"); QVERIFY(placeholder);
        for (const auto &value : retainedProviders) {
            auto card = findItem(window->contentItem(), "providerCard_" + value.toMap()["provider_name"].toString()); QVERIFY(card);
            QTRY_COMPARE(QQmlProperty(card, "border.color").read().value<QColor>(), QColor("#ff5555"));
        }
        QTRY_COMPARE(footerBorder->property("color").value<QColor>(), QColor("#ff5555"));
        QCOMPARE(controller.providers(), retainedProviders);
        auto firstCard = findItem(window->contentItem(), "providerCard_Codex"); QVERIFY(firstCard);
        QTest::mouseMove(window, firstCard->mapToScene(QPointF(12, 12)).toPoint());
        QTest::qWait(50);
        QCOMPARE(QQmlProperty(firstCard, "border.color").read().value<QColor>(), QColor("#ff5555"));
        QVERIFY(window->grabWindow().save(capture("headroom-offline.png")));
        disconnectedState["loading"] = true;
        QVERIFY(window->setProperty("state", disconnectedState));
        QCOMPARE(QQmlProperty(firstCard, "border.color").read().value<QColor>(), QColor("#ff5555"));
        QVERIFY(window->setProperty("state", connectedState));
        QTRY_VERIFY(QQmlProperty(firstCard, "border.color").read().value<QColor>() != QColor("#ff5555"));
        QTRY_COMPARE(footerBorder->property("color").value<QColor>(), QColor("#44475a"));
        // A first connection failure has no cached cards, but its panel must still warn.
        QVERIFY(window->setProperty("providers", QVariantList{}));
        disconnectedState["lastGood"] = 0; disconnectedState["loading"] = false;
        QVERIFY(window->setProperty("state", disconnectedState));
        QTRY_VERIFY(placeholder->isVisible());
        QCOMPARE(QQmlProperty(placeholder, "border.color").read().value<QColor>(), QColor("#ff5555"));
        QVERIFY(window->grabWindow().save(capture("headroom-offline-empty.png")));
        QVERIFY(window->setProperty("state", connectedState));
        QTRY_COMPARE(QQmlProperty(placeholder, "border.color").read().value<QColor>(), QColor("#44475a"));
    }
    void bankedResetDeltaFloatsOnce_data() {
        QTest::addColumn<QSize>("size");
        QTest::newRow("compact") << QSize(460, 600);
        QTest::newRow("wide") << QSize(1180, 940);
    }
    void bankedResetDeltaFloatsOnce() {
        QFETCH(QSize, size);
        QTemporaryDir dir;
        const QString reset = QDateTime::currentDateTimeUtc().addDays(4).toString(Qt::ISODate);
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::snapshotWithCodex(0, 41, 3, reset));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo info; UpdateService updates(false); RemoteUpdateService remote;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &info);
        engine.rootContext()->setContextProperty("updateService", &updates);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remote);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(size);
        window->setProperty("filter", "Claude");
        QTRY_COMPARE(controller.providers().size(), 4);
        QCOMPARE(controller.notifications()->unreadCount(), 0);
        controller.replaceSnapshot(TestUsage::snapshotWithCodex(0, 41, 4, reset));
        QCOMPARE(controller.notifications()->unreadCount(), 1);
        window->show(); window->requestActivate();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.notifications()->unreadCount(), 0);
        auto activity = findItem(window->contentItem(), "notificationButton"); QVERIFY(activity);
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier, activity->mapToScene(QPointF(13, 13)).toPoint());
        auto popup = window->findChild<QObject *>("notificationPopup"); QVERIFY(popup);
        QTRY_VERIFY(popup->property("opened").toBool());
        auto event = findItem(window->contentItem(), "notificationEvent_bankedResets_Codex"); QVERIFY(event);
        QTRY_VERIFY(event->isVisible() && event->width() > 0 && event->height() > 0);
        QSignalSpy popupFrame(window, &QQuickWindow::frameSwapped);
        window->update(); QTRY_VERIFY(!popupFrame.isEmpty());
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier, event->mapToScene(QPointF(event->width()/2, event->height()/2)).toPoint());
        QTRY_VERIFY(!popup->property("visible").toBool());
        QTRY_COMPARE(window->property("filter").toString(), "All providers");
        auto delta = [&]() { return findItem(window->contentItem(), "bankedResetDelta_Codex"); };
        auto counter = [&]() { return findItem(window->contentItem(), "bankedResets_Codex"); };
        auto card = [&]() { return findItem(window->contentItem(), "providerCard_Codex"); };
        // The count sits in the header, so its delta must rise inside its own
        // card rather than over the previous provider or past the scroll view.
        auto deltaInsideCard = [&]() {
            const QRectF bounds = delta()->mapRectToItem(card(), QRectF(QPointF(), delta()->size()));
            return QRectF(QPointF(), card()->size()).contains(bounds);
        };
        QTRY_VERIFY(delta() && delta()->property("running").toBool());
        QCOMPARE(delta()->property("text").toString(), "+1");
        QCOMPARE(counter()->property("text").toString(), "4 resets");
        QCOMPARE(controller.notifications()->unreadCount(), 0);
        QTRY_VERIFY(delta()->property("rise").toDouble() > 5);
        auto scroll = findItem(window->contentItem(), "meterScroll"); QVERIFY(scroll);
        QTRY_VERIFY(delta()->mapToItem(scroll, QPointF()).y() >= 0);
        const QString capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!capture.isEmpty()) {
            QDir().mkpath(capture); QTest::qWait(150);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("banked-plus-%1.png").arg(size.width()))));
        }
        QTRY_VERIFY(!delta()->property("running").toBool());
        QCOMPARE(delta()->opacity(), 0.0);
        QVERIFY(deltaInsideCard());
        controller.replaceSnapshot(TestUsage::snapshotWithCodex(0, 41, 4, reset));
        QTest::qWait(100); QVERIFY(!delta()->property("running").toBool());
        window->hide(); window->show(); window->requestActivate();
        QTest::qWait(100); QVERIFY(!delta()->property("running").toBool());
        controller.replaceSnapshot(TestUsage::snapshotWithCodex(0, 41, 3, reset));
        QTRY_VERIFY(delta()->property("running").toBool());
        QCOMPARE(delta()->property("text").toString(), QString::fromUtf8("−1"));
        if (!capture.isEmpty()) {
            QTest::qWait(250);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("banked-minus-%1.png").arg(size.width()))));
        }
        controller.replaceSnapshot(TestUsage::snapshotWithCodex(0, 41, 0, reset));
        QTRY_COMPARE(delta()->property("text").toString(), QString::fromUtf8("−3"));
        QVERIFY(delta()->property("running").toBool());
        QVERIFY(!counter()->isVisible());
        QVERIFY(delta()->isVisible());
        QTRY_VERIFY(!delta()->property("running").toBool());
        QVERIFY(!counter()->isVisible());
        QVERIFY(deltaInsideCard());
        // At zero the header's reset slot takes no width and adds no spacing.
        auto header = findItem(window->contentItem(), "providerHeader_Codex"); QVERIFY(header);
        auto identity = findItem(window->contentItem(), "providerIdentityGroup_Codex"); QVERIFY(identity);
        QTRY_COMPARE(header->size(), identity->size());
        auto countdown = [&]() { return findItem(window->contentItem(), "meterReset_Codex_weekly"); };
        auto details = [&]() { return findItem(window->contentItem(), "meterResetDetails_Codex_weekly"); };
        QVERIFY(countdown()); QVERIFY(details());
        // Zero must leave the meter footer exactly as it is with no counter at
        // all, with no change to inline/wrapped layout.
        QTRY_COMPARE(details()->implicitWidth(), std::ceil(countdown()->implicitWidth()));
        const auto zeroCountdown = QRectF(countdown()->mapToScene(QPointF()), countdown()->size());
        if (!capture.isEmpty())
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("zero-counter-%1.png").arg(size.width()))));
        auto absent = QJsonDocument::fromJson(TestUsage::snapshotWithCodex(0, 41, 0, reset)).array();
        auto absentCodex = absent[1].toObject(); absentCodex.remove("rate_limit_reset_credits"); absent[1] = absentCodex;
        controller.replaceSnapshot(QJsonDocument(absent).toJson());
        QTRY_VERIFY(countdown());
        QTRY_COMPARE(QRectF(countdown()->mapToScene(QPointF()), countdown()->size()), zeroCountdown);
        // A provider without a weekly bucket still has a real counter and target.
        auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithCodex(0, 41, 1, reset)).array();
        auto codex = providers[1].toObject();
        codex["buckets"] = QJsonArray{codex["buckets"].toArray().first()}; providers[1] = codex;
        controller.replaceSnapshot(QJsonDocument(providers).toJson());
        QTRY_VERIFY(counter() && counter()->isVisible());
        auto flick = scroll->property("contentItem").value<QQuickItem *>(); QVERIFY(flick);
        flick->setProperty("contentY", 0);
        QTRY_VERIFY(delta()->property("running").toBool());
        QCOMPARE(delta()->property("text").toString(), "+1");
        codex["rate_limit_reset_credits"] = QJsonObject{{"available_count", 0}}; providers[1] = codex;
        controller.replaceSnapshot(QJsonDocument(providers).toJson());
        QTRY_VERIFY(!counter()->isVisible());
        QTRY_COMPARE(delta()->property("text").toString(), QString::fromUtf8("−1"));
        QVERIFY(delta()->property("running").toBool());
        QTRY_VERIFY(!delta()->property("running").toBool());
        QVERIFY(card());
        const auto zeroHeaderSize = card()->size();
        codex.remove("rate_limit_reset_credits"); providers[1] = codex;
        controller.replaceSnapshot(QJsonDocument(providers).toJson());
        QTRY_VERIFY(card());
        QTRY_COMPARE(card()->size(), zeroHeaderSize);
        window->hide();
    }
    void bankedResetsFollowWeeklyCriticalState() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto capture = [&](const QString &name) {
            const QString requested = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
            if (!requested.isEmpty()) { QDir().mkpath(requested); return QDir(requested).filePath(name); }
            return dir.filePath(name);
        };
        ControllerFixture controller(dir.filePath("settings.json"));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);

        auto resetLabel = [&] {
            return findItem(window->contentItem(), "bankedResets_Codex");
        };
        auto label = resetLabel(); QVERIFY(label);
        QTRY_VERIFY(label->isVisible());
        QCOMPARE(label->property("text").toString(), QString("3 resets"));
        const QColor muted = label->property("color").value<QColor>();
        QVERIFY(muted != QColor("#ff5555"));
        QVERIFY(window->grabWindow().save(capture("headroom-banked-resets.png")));

        const QString halfWeekReset = QDateTime::currentDateTimeUtc().addSecs(7 * 86400 / 2).toString(Qt::ISODate);
        controller.replaceSnapshot(TestUsage::snapshotWithCodex(0, 41, 0, halfWeekReset));
        label = resetLabel(); QVERIFY(label); QTRY_VERIFY(!label->isVisible());

        auto missing = QJsonDocument::fromJson(TestUsage::snapshotWithCodex(0, 41, 3, halfWeekReset)).array();
        auto missingCodex = missing[1].toObject(); missingCodex.remove("rate_limit_reset_credits"); missing[1] = missingCodex;
        controller.replaceSnapshot(QJsonDocument(missing).toJson());
        label = resetLabel(); QVERIFY(label); QTRY_VERIFY(!label->isVisible());

        auto failed = QJsonDocument::fromJson(TestUsage::snapshotWithCodex(0, 41, 3, halfWeekReset)).array();
        auto failedCodex = failed[1].toObject(); failedCodex["error"] = "Unavailable"; failedCodex["is_success"] = false; failed[1] = failedCodex;
        controller.replaceSnapshot(QJsonDocument(failed).toJson());
        // Failed providers have no meters, so the weekly footer is removed too.
        QTRY_VERIFY(!resetLabel() || !resetLabel()->isVisible());

        controller.replaceSnapshot(TestUsage::snapshotWithCodex(0, 41, 1, halfWeekReset));
        label = resetLabel(); QVERIFY(label); QTRY_VERIFY(label->isVisible());
        QCOMPARE(label->property("text").toString(), QString("1 reset"));
        QCOMPARE(label->property("color").value<QColor>(), muted);

        for (const auto &[weekly, severity] : QList<QPair<int, int>>{{56, 1}, {68, 2}, {80, 3}, {73, 3}, {68, 2}}) {
            controller.replaceSnapshot(TestUsage::snapshotWithCodex(0, weekly, 3, halfWeekReset));
            label = resetLabel(); QVERIFY(label);
            QTRY_COMPARE(controller.concern("Codex", QVariantMap{{"id", "weekly"}})["severity"].toInt(), severity);
            const QColor expected = severity == 3 ? QColor("#ff5555") : muted;
            QTRY_COMPARE(label->property("color").value<QColor>(), expected);
            QCOMPARE(label->property("text").toString(), QString("3 resets"));
            if (severity == 3 && weekly == 80)
                QVERIFY(window->grabWindow().save(capture("headroom-banked-resets-critical.png")));
        }

        controller.replaceSnapshot(TestUsage::snapshotWithCodex(90, 41, 3, halfWeekReset));
        label = resetLabel(); QVERIFY(label);
        QTRY_COMPARE(controller.concern("Codex", QVariantMap{{"id", "session"}})["severity"].toInt(), 3);
        QTRY_COMPARE(controller.concern("Codex", QVariantMap{{"id", "weekly"}})["severity"].toInt(), 0);
        QTRY_COMPARE(label->property("color").value<QColor>(), muted);

        UrlCapture opened;
        QDesktopServices::setUrlHandler("https", &opened, "capture");
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier,
                          label->mapToScene(QPointF(label->width() / 2, label->height() / 2)).toPoint());
        QVERIFY(label->property("activeFocusOnTab").toBool());
        label->forceActiveFocus(); QTRY_VERIFY(label->hasActiveFocus());
        QTest::keyClick(window, Qt::Key_Return);
        QTest::keyClick(window, Qt::Key_Space);
        QDesktopServices::unsetUrlHandler("https");
        QCOMPARE(opened.urls, QList<QUrl>({QUrl("https://chatgpt.com/codex/settings/usage"),
            QUrl("https://chatgpt.com/codex/settings/usage"), QUrl("https://chatgpt.com/codex/settings/usage")}));
    }
    void claudeBankedResetsRenderWithoutInvokingActions() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::snapshotWithClaude(40, 60, 3, true));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto label = [&] { return findItem(window->contentItem(), "bankedResets_Claude"); };
        auto button = [&] { return findItem(window->contentItem(), "useBankedReset_Claude"); };
        QVERIFY(label()); QTRY_VERIFY(label()->isVisible());
        QCOMPARE(label()->property("text").toString(), "3 resets");
        QVERIFY(button()); QTRY_VERIFY(button()->isVisible());
        const QString requested = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        const QString captureDir = requested.isEmpty() ? dir.path() : requested;
        QVERIFY(QDir().mkpath(captureDir));
        QVERIFY(window->grabWindow().save(QDir(captureDir).filePath("headroom-claude-banked-resets.png")));
        // The button appears from 90% weekly usage without Anthropic's usable_now.
        // Captures come before the assertion so the boundary renders in both states.
        for (const double weekly : {89.99, 90.0}) {
            controller.replaceSnapshot(TestUsage::snapshotWithClaude(40, weekly, 3, QJsonValue::Null));
            QVERIFY(button());
            for (int width : {460, 1000}) {
                window->resize(width, 1000); QTest::qWait(100);
                QVERIFY(window->grabWindow().save(QDir(captureDir).filePath(
                    QString("headroom-claude-reset-boundary-weekly%1-%2.png").arg(weekly).arg(width))));
            }
            QTRY_COMPARE(button()->isVisible(), weekly >= 90);
        }
        struct Reading { double session, weekly; int count; QJsonValue usable; bool visible; };
        const QList<Reading> readings{{40, 60, 3, false, false}, {89.99, 89.99, 3, QJsonValue::Null, false},
            {90, 40, 3, false, true}, {40, 90, 3, QJsonValue::Null, true}, {94, 94, 3, QJsonValue::Null, true},
            {95, 40, 3, false, true}, {40, 95, 3, false, true}, {100, 40, 3, true, true},
            {40, 100, 3, true, true}, {100, 100, 0, true, false}};
        // Visibility and labels only. DO NOT click, confirm, arm, or invoke a reset.
        for (const auto &reading : readings) {
            controller.replaceSnapshot(TestUsage::snapshotWithClaude(reading.session, reading.weekly, reading.count, reading.usable));
            QVERIFY(button()); QTRY_COMPARE(button()->isVisible(), reading.visible);
            QTRY_COMPARE(label()->isVisible(), reading.count > 0);
            // Visible is not eligible: Use now still needs usable_now == true.
            QCOMPARE(controller.resetState("Claude").value("eligible").toBool(), reading.visible && reading.usable == QJsonValue(true));
        }
        controller.replaceSnapshot(TestUsage::snapshotWithClaude(100, 100, 3, true, "invalid"));
        QTRY_VERIFY(!button()->isVisible());
        controller.replaceSnapshot(TestUsage::snapshotWithClaude(40, 60, 1, true));
        QTRY_COMPARE(label()->property("text").toString(), "1 reset");
        auto noWeekly = QJsonDocument::fromJson(TestUsage::snapshotWithClaude(95, 60, 3, false)).array();
        auto claude = noWeekly[0].toObject();
        claude["buckets"] = QJsonArray{claude["buckets"].toArray().first()}; noWeekly[0] = claude;
        controller.replaceSnapshot(QJsonDocument(noWeekly).toJson());
        QVERIFY(label()); QTRY_VERIFY(label()->isVisible());
        QVERIFY(button()); QTRY_VERIFY(button()->isVisible());
        auto card = findItem(window->contentItem(), "providerCard_Claude"); QVERIFY(card);
        QCOMPARE(card->property("usageUrl").toString(), "https://claude.ai/settings/usage");
        for (int width : {460, 1000}) {
            window->resize(width, 1000);
            QTest::qWait(100);
            QVERIFY(!label()->property("truncated").toBool());
            QVERIFY(window->grabWindow().save(QDir(captureDir).filePath(QString("headroom-claude-banked-resets-%1.png").arg(width))));
        }
        claude.remove("rate_limit_reset_credits"); noWeekly[0] = claude;
        controller.replaceSnapshot(QJsonDocument(noWeekly).toJson());
        QTRY_VERIFY(!label() || !label()->isVisible());
        claude["error"] = "Unavailable"; claude["is_success"] = false; noWeekly[0] = claude;
        controller.replaceSnapshot(QJsonDocument(noWeekly).toJson());
        QTRY_VERIFY(!button() || !button()->isVisible());
    }
    void claudeBankedResetKindsShowBreakdownWithoutInvokingActions() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QJsonArray kinds{
            TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly", "weekly_fable"},
                false, "2026-12-10T22:00:00Z"),
            TestUsage::claudeResetKind("fable", "Fable reset", 2, true, {"weekly_fable"}, true,
                "2027-03-09T07:59:00Z")};
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::snapshotWithClaudeKinds(40, 60, kinds));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto label = [&] { return findItem(window->contentItem(), "bankedResets_Claude"); };
        QVERIFY(label());
        QTRY_VERIFY(label()->isVisible());
        // The control shares the header at narrow widths and sits below it at wide widths.
        auto card = findItem(window->contentItem(), "providerCard_Claude"); QVERIFY(card);
        auto header = findItem(window->contentItem(), "providerHeader_Claude"); QVERIFY(header);
        auto control = findItem(window->contentItem(), "bankedResetControl_Claude"); QVERIFY(control);
        auto leftEdge = [&](QQuickItem *item) { return item->mapToItem(window->contentItem(), QPointF(0, 0)).x(); };
        QTRY_VERIFY2(!label()->property("truncated").toBool(), "the reset count is elided");
        QTRY_VERIFY(leftEdge(label()) >= leftEdge(card));
        QTRY_VERIFY(qAbs(control->mapToItem(card, QPointF(control->width(), 0)).x() - (card->width() - 18)) < 1);
        QTRY_VERIFY(control->mapToItem(card, QPointF()).y() < header->mapToItem(card, QPointF(header->width(), header->height())).y());
        const auto capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!capture.isEmpty()) {
            QDir().mkpath(capture);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath("claude-reset-kinds.png")));
        }
        // The full kind breakdown remains available in the tooltip at both widths.
        const QSize compactSize = window->size();
        window->resize(1400, compactSize.height());
        QTRY_COMPARE(label()->property("text").toString(), QString("3 resets"));
        QTRY_VERIFY(!label()->property("truncated").toBool());
        QTRY_VERIFY(leftEdge(label()) >= leftEdge(card));
        QTRY_VERIFY(control->mapToItem(card, QPointF()).y() >= header->mapToItem(card, QPointF(0, header->height())).y());
        if (!capture.isEmpty())
            QVERIFY(window->grabWindow().save(QDir(capture).filePath("claude-reset-kinds-wide.png")));
        window->resize(compactSize);
        QTRY_VERIFY(!label()->property("truncated").toBool());
        // Hover details explain each kind without adding any action.
        const QString details = label()->property("detailText").toString();
        QVERIFY(details.contains("1 weekly reset"));
        QVERIFY(details.contains("2 Fable resets"));
        QVERIFY(details.contains("Refills Weekly and Fable"));
        QVERIFY(details.contains("Returns what Fable used to your weekly limit"));
        QVERIFY(details.contains("Expires"));
        auto button = findItem(window->contentItem(), "useBankedReset_Claude"); QVERIFY(button);
        QVERIFY(button->isVisible());
        // Removing the breakdown keeps the compact total and clears its details.
        controller.replaceSnapshot(TestUsage::snapshotWithClaude(40, 60, 3, true));
        QTRY_COMPARE(label()->property("text").toString(), QString("3 resets"));
        QVERIFY(!label()->property("detailText").toString().contains("Refills"));
    }
    void claudeAutomaticResetCardRendersServerStateWithoutActions() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QJsonArray kinds{
            TestUsage::claudeResetKind("weekly", "weekly reset", 1, true, {"weekly", "weekly_fable"}),
            TestUsage::claudeResetKind("fable", "Fable reset", 2, true, {"weekly_fable"}, true)};
        auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithClaudeKinds(100, 100, kinds)).array();
        auto claude = providers[0].toObject();
        claude["reset_automation"] = QJsonObject{{"armed", true},
            {"armed_at", QDateTime::currentDateTimeUtc().addSecs(-60).toString(Qt::ISODate)},
            {"window_ends_at", QDateTime::currentDateTimeUtc().addDays(3).toString(Qt::ISODate)},
            {"kinds", QJsonArray{"weekly"}},
            {"account_fingerprint", QString(64, QLatin1Char('b'))},
            {"last_event", QJsonObject{{"at", QDateTime::currentDateTimeUtc().addSecs(-60).toString(Qt::ISODate)},
                {"event", "canceled"}, {"outcome", QJsonValue::Null}, {"reason", "user"}, {"kind", QJsonValue::Null}}}};
        providers[0] = claude;
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(providers).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto button = [&] { return findItem(window->contentItem(), "useBankedReset_Claude"); };
        QVERIFY(button()); QTRY_VERIFY(button()->isVisible());
        QCOMPARE(controller.resetState("Claude").value("phase").toString(), QString("armed"));
        QCOMPARE(button()->property("text").toString(), QString("Auto…"));
        const QString requested = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        const QString captureDir = requested.isEmpty() ? dir.path() : requested;
        QVERIFY(QDir().mkpath(captureDir));
        for (int width : {460, 1000}) {
            QSignalSpy frame(window, &QQuickWindow::frameSwapped);
            window->resize(width, 1000); window->requestUpdate();
            QVERIFY(frame.wait(2000));
            QVERIFY(window->grabWindow().save(QDir(captureDir).filePath(
                QString("headroom-claude-automatic-arm-%1.png").arg(width))));
        }
    }
    void codexBankedResetButtonAppearsAt90WithoutInvokingActions() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString reset = QDateTime::currentDateTimeUtc().addDays(4).toString(Qt::ISODate);
        // snapshotWithCodex has no account binding; the button needs the server's opaque fingerprint.
        auto bound = [&](double weekly, int count, const QString &fingerprint = QString(64, 'c')) {
            auto providers = QJsonDocument::fromJson(TestUsage::snapshotWithCodex(0, weekly, count, reset)).array();
            auto codex = providers[1].toObject();
            codex["rate_limit_reset_credits"] = QJsonObject{{"available_count", count}, {"account_fingerprint", fingerprint}};
            providers[1] = codex;
            return QJsonDocument(providers).toJson();
        };
        ControllerFixture controller(dir.filePath("settings.json"), bound(89.99, 3));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto button = [&] { return findItem(window->contentItem(), "useBankedReset_Codex"); };
        const QString requested = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        const QString captureDir = requested.isEmpty() ? dir.path() : requested;
        QVERIFY(QDir().mkpath(captureDir));
        // Visibility and eligibility only. DO NOT click, confirm, arm, or invoke a reset.
        for (const double weekly : {89.99, 90.0}) {
            controller.replaceSnapshot(bound(weekly, 3));
            QVERIFY(button());
            for (int width : {460, 1000}) {
                window->resize(width, 1000); QTest::qWait(100);
                QVERIFY(window->grabWindow().save(QDir(captureDir).filePath(
                    QString("headroom-codex-reset-boundary-weekly%1-%2.png").arg(weekly).arg(width))));
            }
            QTRY_COMPARE(button()->isVisible(), weekly >= 90);
        }
        // ChatGPT offers its options from 90% weekly usage. With a fresh bound
        // reading the same floor permits immediate use, so the entry opens choices.
        struct Reading { double weekly; int count; QString fingerprint; bool offered; };
        const QList<Reading> readings{{89.99, 3, QString(64, 'c'), false}, {90, 3, QString(64, 'c'), true},
            {94.99, 3, QString(64, 'c'), true}, {95, 3, QString(64, 'c'), true}, {99.99, 3, QString(64, 'c'), true},
            {100, 3, QString(64, 'c'), true}, {95, 0, QString(64, 'c'), false}, {95, 3, "invalid", false}};
        for (const auto &reading : readings) {
            controller.replaceSnapshot(bound(reading.weekly, reading.count, reading.fingerprint));
            QVERIFY(button()); QTRY_COMPARE(button()->isVisible(), reading.offered);
            QTRY_COMPARE(button()->isEnabled(), reading.offered);
            if (reading.offered) QCOMPARE(button()->property("text").toString(), QString("Options…"));
            const auto state = controller.resetState("Codex");
            QCOMPARE(state.value("visible").toBool(), reading.offered);
            QCOMPARE(state.value("enabled").toBool(), reading.offered);
            QCOMPARE(state.value("eligible").toBool(), reading.offered);
            QCOMPARE(state.value("phase").toString(), reading.offered ? QString("choices") : QString("hidden"));
        }
    }
    static QByteArray weeklyPayload(double claude, double codex) {
        const auto reset = QDateTime::currentDateTimeUtc().addDays(6).toString(Qt::ISODate);
        const auto session = QDateTime::currentDateTimeUtc().addSecs(4 * 3600).toString(Qt::ISODate);
        QJsonArray rows;
        for (const auto &[name, used] : {std::pair{QStringLiteral("Claude"), claude}, std::pair{QStringLiteral("Codex"), codex}})
            rows.append(QJsonObject{{"provider_name", name}, {"error", QJsonValue::Null}, {"is_success", true},
                {"needs_reauth", false}, {"buckets", QJsonArray{
                    QJsonObject{{"id", "session"}, {"label", "5-Hour"}, {"utilization", 5}, {"resets_at", session}},
                    QJsonObject{{"id", "weekly"}, {"label", "Weekly"}, {"utilization", used}, {"resets_at", reset}}}}});
        return QJsonDocument(rows).toJson();
    }
    void meterDisplaySettingsAndContextMenu() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        ControllerFixture controller(dir.filePath("settings.json"), weeklyPayload(20, 97));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty()); auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        TrayPopup popup(window, true); popup.show(); QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 2);
        QTRY_VERIFY(findItem(window->contentItem(), "meterValue_Codex_weekly"));
        const auto value = findItem(window->contentItem(), "meterValue_Codex_weekly");
        const QPoint label = value->mapToScene(QPointF(value->width() / 2, value->height() / 2)).toPoint();
        const auto shown = [&](const QString &meter) {
            return findItem(window->contentItem(), "meterPercent_" + meter)->property("text").toString() + " "
                + findItem(window->contentItem(), "meterUnit_" + meter)->property("text").toString();
        };
        QCOMPARE(shown("Codex_weekly"), QStringLiteral("97% used"));
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier, label);
        QCOMPARE(shown("Codex_weekly"), QStringLiteral("97% used"));

        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QVERIFY(QMetaObject::invokeMethod(panel, "open")); QTRY_VERIFY(panel->property("opened").toBool());
        const auto display = findItem(window->contentItem(), "meterDisplay"); QVERIFY(display);
        QCOMPARE(display->property("currentIndex").toInt(), 0);
        QVERIFY(display->setProperty("currentIndex", 1));
        QVERIFY(QMetaObject::invokeMethod(panel, "saveAndConnect"));
        QTRY_VERIFY(!panel->property("opened").toBool());
        QTRY_COMPARE(shown("Codex_weekly"), QStringLiteral("3% left"));
        QCOMPARE(shown("Claude_session"), QStringLiteral("95% left"));
        QVERIFY(SettingsService(controller.settingsPath(), false).value().showRemaining);

        const auto menu = window->findChild<QObject *>("meterDisplayMenu"); QVERIFY(menu);
        for (const auto &part : {"meterPercent_Codex_weekly", "usageGraph_Claude_weekly"}) {
            const auto item = findItem(window->contentItem(), part); QVERIFY(item);
            const bool before = controller.showRemaining();
            const auto point = item->mapToScene(QPointF(item->width() / 2, item->height() / 2)).toPoint();
            QTest::mouseClick(window, Qt::RightButton, Qt::NoModifier, point);
            QTRY_VERIFY(menu->property("opened").toBool());
            QVERIFY(!window->property("presentingNotifications").toBool());
            QTest::keyClick(window, Qt::Key_Escape);
            QTRY_VERIFY(!menu->property("visible").toBool());
            QVERIFY(window->isVisible());
            QCOMPARE(controller.showRemaining(), before);
            QTest::mouseClick(window, Qt::RightButton, Qt::NoModifier, point);
            QTRY_VERIFY(menu->property("opened").toBool());
            QTest::keyClick(window, Qt::Key_Down); QTest::keyClick(window, Qt::Key_Return);
            QTRY_COMPARE(controller.showRemaining(), !before);
            QTRY_VERIFY(!menu->property("opened").toBool());
            QCOMPARE(SettingsService(controller.settingsPath(), false).value().showRemaining, !before);
            QCOMPARE(shown("Codex_weekly"), before ? QStringLiteral("97% used") : QStringLiteral("3% left"));
        }
        QVERIFY(QMetaObject::invokeMethod(panel, "open")); QTRY_VERIFY(panel->property("opened").toBool());
        QCOMPARE(display->property("currentIndex").toInt(), 1);
        QTest::keyClick(window, Qt::Key_Escape);
        QTRY_VERIFY(!panel->property("visible").toBool());
    }
    void trayFollowsTheProviderClosestToALimit() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        ControllerFixture controller(dir.filePath("settings.json"), weeklyPayload(20, 97));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty()); auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->show(); QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 2);
        const auto glows = [&](const QString &name) {
            const auto item = findItem(window->contentItem(), "trayMeterGlow_" + name + "_0");
            return item && item->isVisible();
        };
        const auto menuText = [&](const QString &name) {
            const auto header = findItem(window->contentItem(), "providerHeader_" + name);
            const auto menu = header ? header->findChild<QObject *>("providerMenu_" + name) : nullptr;
            QQuickItem *item = nullptr;
            if (menu) QMetaObject::invokeMethod(menu, "itemAt", Q_RETURN_ARG(QQuickItem *, item), Q_ARG(int, 0));
            return item ? item->property("text").toString() : QString();
        };
        // The default keeps the first provider even though ChatGPT is closer to its limit.
        QCOMPARE(controller.trayProvider(), QStringLiteral("Claude"));
        QCOMPARE(controller.trayMeter(), QString());
        QTRY_VERIFY(glows("Claude")); QVERIFY(!glows("Codex"));
        QCOMPARE(menuText("Codex"), QStringLiteral("Move to top / use in tray"));

        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QVERIFY(QMetaObject::invokeMethod(panel, "open")); QTRY_VERIFY(panel->property("opened").toBool());
        auto choice = findItem(window->contentItem(), "trayProvider"); QVERIFY(choice); QVERIFY(choice->isVisible());
        QCOMPARE(choice->property("currentIndex").toInt(), 0);
        QVERIFY(choice->setProperty("currentIndex", 1));
        QVERIFY(QMetaObject::invokeMethod(panel, "saveAndConnect"));
        QTRY_VERIFY(!panel->property("opened").toBool());
        QCOMPARE(SettingsService(controller.settingsPath(), false).value().trayProvider, QStringLiteral("constrained"));
        QCOMPARE(controller.trayProvider(), QStringLiteral("Codex"));
        QCOMPARE(controller.trayMeter(), QStringLiteral("weekly"));
        QTRY_VERIFY(glows("Codex")); QVERIFY(!glows("Claude"));
        QCOMPARE(menuText("Codex"), QStringLiteral("Move to top"));

        controller.replaceSnapshot(weeklyPayload(99.6, 10));
        QCOMPARE(controller.trayProvider(), QStringLiteral("Claude"));
        QTRY_VERIFY(glows("Claude")); QVERIFY(!glows("Codex"));

        QVERIFY(QMetaObject::invokeMethod(panel, "open")); QTRY_VERIFY(panel->property("opened").toBool());
        QCOMPARE(choice->property("currentIndex").toInt(), 1);
        QVERIFY(choice->setProperty("currentIndex", 0));
        QVERIFY(QMetaObject::invokeMethod(panel, "saveAndConnect"));
        QTRY_VERIFY(!panel->property("opened").toBool());
        controller.replaceSnapshot(weeklyPayload(10, 99.6));
        QCOMPARE(controller.trayProvider(), QStringLiteral("Claude"));
        QCOMPARE(controller.trayMeter(), QString());
        QCOMPARE(menuText("Codex"), QStringLiteral("Move to top / use in tray"));
    }
    void preservesAndDisplaysCustomInterval() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QFile settings(dir.filePath("settings.json")); QVERIFY(settings.open(QIODevice::WriteOnly));
        const QByteArray savedSettings = QByteArrayLiteral("{\"schemaVersion\":1,\"connectionMode\":\"ssh\",\"url\":\"\",\"token\":\"\",\"sshUrl\":\"ssh://saved.example.test\",\"interval\":900,\"notifications\":true,\"primary\":\"Claude\",\"order\":[\"Claude\",\"Codex\",\"Cursor\",\"Grok\"]}");
        QVERIFY(settings.write(savedSettings) > 0);
        settings.close();
        CredentialServiceOptions credentials; credentials.enabled = false;
        ControllerFixture controller(settings.fileName());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty()); auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel); QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool()); QCOMPARE(panel->property("selectedInterval").toInt(), 900);
        auto interval = findItem(window->contentItem(), "refreshInterval"); QVERIFY(interval);
        QCOMPARE(interval->property("displayText").toString(), QString("15 minutes"));
        auto sshMode = findItem(window->contentItem(), "sshMode"); QVERIFY(sshMode);
        auto sshUrl = findItem(window->contentItem(), "sshUrl"); QVERIFY(sshUrl);
        QVERIFY(sshMode->property("checked").toBool());
        QCOMPARE(sshUrl->property("text").toString(), QStringLiteral("ssh://saved.example.test"));
        QVERIFY(sshUrl->isVisible());
        auto save = findItem(window->contentItem(), "saveConnection"); QVERIFY(save);
        QVERIFY(QMetaObject::invokeMethod(panel, "saveAndConnect"));
        QCOMPARE(controller.settings()["interval"].toInt(), 900);
        QVERIFY(QMetaObject::invokeMethod(panel, "close"));
    }
    void escapeClosesOverlayThenHidesToTray() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        CredentialServiceOptions credentials; credentials.enabled = false;
        ControllerFixture controller(dir.filePath("settings.json"));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        TrayPopup popup(window, true);
        popup.show();
        window->requestActivate();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_VERIFY(window->isVisible());
        QVERIFY(!window->findChild<QObject *>("escapeShortcut"));
        QTRY_COMPARE(controller.providers().size(), 4);

        auto filterButton = findItem(window->contentItem(), "providerFilter"); QVERIFY(filterButton);
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier,
                          filterButton->mapToScene(QPointF(filterButton->width() / 2, filterButton->height() / 2)).toPoint());
        auto filterMenu = window->findChild<QObject *>("providerFilterMenu"); QVERIFY(filterMenu);
        QTRY_VERIFY(filterMenu->property("opened").toBool());
        QTest::keyClick(window, Qt::Key_Escape);
        QTRY_VERIFY(!filterMenu->property("opened").toBool());
        QVERIFY(window->isVisible());

        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool());
        QTest::keyClick(window, Qt::Key_Escape);
        QTRY_VERIFY(!panel->property("opened").toBool());
        QVERIFY(window->isVisible());

        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool());
        auto sshMode = findItem(window->contentItem(), "sshMode"); QVERIFY(sshMode);
        QVERIFY(sshMode->setProperty("checked", true));
        auto sshUrl = findItem(window->contentItem(), "sshUrl"); QVERIFY(sshUrl);
        QTRY_VERIFY(sshUrl->isVisible());
        escapeFocusedItem(sshUrl);
        QTRY_VERIFY(!panel->property("opened").toBool());
        QVERIFY(window->isVisible());

        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool());
        auto interval = findItem(window->contentItem(), "refreshInterval"); QVERIFY(interval);
        auto comboPopup = interval->property("popup").value<QObject *>(); QVERIFY(comboPopup);
        QVERIFY(QMetaObject::invokeMethod(comboPopup, "open"));
        QTRY_VERIFY(comboPopup->property("opened").toBool());
        QTest::keyClick(window, Qt::Key_Escape);
        QTRY_VERIFY(!panel->property("opened").toBool());
        QVERIFY(window->isVisible());

        auto diagnostics = window->findChild<QObject *>("diagnosticsPanel"); QVERIFY(diagnostics);
        QVERIFY(QMetaObject::invokeMethod(diagnostics, "open"));
        QTRY_VERIFY(diagnostics->property("opened").toBool());
        auto log = findItem(window->contentItem(), "diagnosticLog"); QVERIFY(log);
        QVERIFY(log->property("readOnly").toBool());
        QVERIFY(log->property("selectByMouse").toBool());
        QCOMPARE(log->property("placeholderText").toString(), QString("No events recorded."));
        QCOMPARE(log->objectName(), QString("diagnosticLog"));
        escapeFocusedItem(log);
        QTRY_VERIFY(!diagnostics->property("opened").toBool());
        QVERIFY(window->isVisible());

        window->requestActivate();
        QTRY_VERIFY(window->isActive());
        QTest::keyClick(window, Qt::Key_Escape);
        QTRY_VERIFY(!window->isVisible());
    }
    void museSignInCardShowsIconAndOpensMuse() {
        QTemporaryDir dir;
        const QJsonObject provider{{"provider_name", "Muse"}, {"subtitle", QJsonValue::Null}, {"is_success", false},
            {"needs_reauth", false}, {"error", "Sign in at muse.ai."}, {"buckets", QJsonArray{}},
            {"auth", QJsonObject{{"state", "signed_out"}, {"source", QJsonValue::Null}, {"sign_in_command", QJsonValue::Null},
                {"sign_in_url", "https://muse.ai"}, {"accepts_browser_credentials", true}, {"checked", QJsonArray{}}}}};
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(QJsonArray{provider}).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 700);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 1);
        auto card = findItem(window->contentItem(), "providerCard_Muse"); QVERIFY(card);
        auto icon = findItem(card, "providerIcon_Muse"); QVERIFY(icon);
        QVERIFY(icon->isVisible());
        QCOMPARE(icon->property("source").toUrl(), QUrl("qrc:/provider-icons/muse.svg"));
        QTRY_COMPARE(findItem(card, "providerErrorTitle_Muse")->property("text").toString(), QStringLiteral("Not signed in"));
        QVERIFY(!findItem(card, "providerErrorLink_Muse"));
        QVERIFY(!findItem(card, "providerCopyCommand_Muse")->isVisible());
        auto open = findItem(card, "providerOpenLogin_Muse"); QVERIFY(open); QVERIFY(open->isVisible());
        QCOMPARE(open->property("text").toString(), QStringLiteral("Open muse.ai"));
        UrlCapture capture;
        QDesktopServices::setUrlHandler("https", &capture, "capture");
        QVERIFY(QMetaObject::invokeMethod(open, "clicked"));
        QDesktopServices::unsetUrlHandler("https");
        QCOMPARE(capture.urls, QList<QUrl>{QUrl("https://muse.ai")});
    }
    void cursorLoginMessageOpensOnlyTheFixedLoginPage() {
        QTemporaryDir dir;
        auto provider = QJsonDocument::fromJson(TestUsage::snapshot()).array()[2].toObject();
        provider["error"] = "Log in to cursor.com, or push Cursor credentials from the tray.";
        provider["is_success"] = false;
        provider["needs_reauth"] = false; // Older servers omit the flag for missing credentials.
        provider["buckets"] = QJsonArray{};
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(QJsonArray{provider}).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(539, 600);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 1);
        auto card = findItem(window->contentItem(), "providerCard_Cursor"); QVERIFY(card);
        auto message = findItem(card, "providerError_Cursor"); QVERIFY(message);
        QTRY_VERIFY(message->isVisible());
        // The link affordances live on an overlay; the message itself stays plain static text.
        auto link = findItem(card, "providerErrorLink_Cursor"); QVERIFY(link);
        QVERIFY(link->activeFocusOnTab());
        QVERIFY(!message->activeFocusOnTab());
        QVERIFY(accessibleActions(link).contains(QAccessibleActionInterface::pressAction()));
        UrlCapture capture;
        QDesktopServices::setUrlHandler("https", &capture, "capture");
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier,
            message->mapToScene(QPointF(message->width()/2, message->height()/2)).toPoint());
        link->forceActiveFocus();
        QTest::keyClick(window, Qt::Key_Return);
        QTest::keyClick(window, Qt::Key_Space);
        provider["needs_reauth"] = true;
        provider["error"] = "Cursor session expired. Log in to cursor.com again.";
        card->setProperty("provider", provider.toVariantMap());
        QCOMPARE(findItem(card, "providerErrorLink_Cursor"), link);
        QTest::keyClick(window, Qt::Key_Return);
        const auto urls = capture.urls;
        QDesktopServices::unsetUrlHandler("https");
        QCOMPARE(urls, QList<QUrl>(4, QUrl("https://cursor.com/login")));
        provider["needs_reauth"] = false;
        provider["error"] = "Cursor usage request failed with HTTP 500.";
        card->setProperty("provider", provider.toVariantMap());
        QVERIFY(!card->property("cursorLoginRequired").toBool());
        // Ordinary errors advertise no press action and take no tab stop.
        QVERIFY(!findItem(card, "providerErrorLink_Cursor"));
        QVERIFY(!message->activeFocusOnTab());
        QVERIFY(!accessibleActions(message).contains(QAccessibleActionInterface::pressAction()));
        provider["provider_name"] = "Grok"; provider["needs_reauth"] = true;
        card->setProperty("provider", provider.toVariantMap());
        QVERIFY(!card->property("cursorLoginRequired").toBool());
        QVERIFY(!findItem(card, "providerErrorLink_Grok"));
        provider["provider_name"] = "Cursor";
        provider["auth"] = QJsonObject{{"state", "signed_out"}, {"source", QJsonValue::Null},
            {"sign_in_command", "cursor-agent login"}, {"sign_in_url", "https://cursor.com/login"},
            {"accepts_browser_credentials", true}, {"checked", QJsonArray{}}};
        card->setProperty("provider", provider.toVariantMap());
        QTRY_COMPARE(findItem(card, "providerErrorTitle_Cursor")->property("text").toString(), QStringLiteral("Not signed in"));
        QVERIFY(!findItem(card, "providerErrorLink_Cursor")); QVERIFY(!message->isVisible());
        auto firstLine = findItem(card, "providerLoginLine_Cursor_0"); QVERIFY(firstLine);
        QCOMPARE(firstLine->property("text").toString(), QStringLiteral("Headroom couldn't find a Cursor sign-in."));
        auto command = findItem(card, "providerCopyCommand_Cursor"); QVERIFY(command); QVERIFY(command->isVisible());
        command->forceActiveFocus(); QTest::keyClick(window, Qt::Key_Space);
        QCOMPARE(QGuiApplication::clipboard()->text(), QStringLiteral("cursor-agent login"));
        auto open = findItem(card, "providerOpenLogin_Cursor"); QVERIFY(open); QVERIFY(open->isVisible());
        QCOMPARE(open->property("text").toString(), QStringLiteral("Open cursor.com"));
        QDesktopServices::setUrlHandler("https", &capture, "capture");
        open->forceActiveFocus(); QTest::keyClick(window, Qt::Key_Space);
        QDesktopServices::unsetUrlHandler("https"); QCOMPARE(capture.urls.last(), QUrl("https://cursor.com/login"));
        const auto loginCapture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!loginCapture.isEmpty()) {
            QSignalSpy frame(window, &QQuickWindow::frameSwapped); window->update(); QTRY_VERIFY(!frame.isEmpty());
            QVERIFY(window->grabWindow().save(QDir(loginCapture).filePath(QStringLiteral("login-sources-card.png"))));
        }
        auto auth = provider["auth"].toObject(); auth["state"] = "expired";
        auth["source"] = QJsonObject{{"kind", "cli"}, {"name", "cursor-agent"}}; auth["sign_in_url"] = QJsonValue::Null;
        provider["auth"] = auth; card->setProperty("provider", provider.toVariantMap());
        QTRY_COMPARE(findItem(card, "providerErrorTitle_Cursor")->property("text").toString(), QStringLiteral("Sign-in expired"));
        QVERIFY(!open->isVisible());
        auth["state"] = "signed_in"; provider["auth"] = auth; card->setProperty("provider", provider.toVariantMap());
        QTRY_COMPARE(findItem(card, "providerErrorTitle_Cursor")->property("text").toString(), QStringLiteral("Usage is unavailable"));
        QVERIFY(!command->isVisible());
    }
    void updateIndicatorsNavigateWithoutApplying_data() {
        QTest::addColumn<QSize>("size");
        QTest::newRow("minimum") << QSize(460, 420);
        QTest::newRow("default-width") << QSize(539, 893);
        QTest::newRow("compact") << QSize(699, 600);
        QTest::newRow("wide-boundary") << QSize(700, 600);
        QTest::newRow("wide") << QSize(960, 900);
    }
    void updateIndicatorsNavigateWithoutApplying() {
        QFETCH(QSize, size);
        QTemporaryDir dir; QVERIFY(dir.isValid());
        ControllerFixture controller(dir.filePath("settings.json"));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        QScopedPointer<QObject> services;
        QQmlApplicationEngine engine;
        // UI-only states: no real updater, remote command, or account action can run.
        QQmlComponent fixtures(&engine);
        fixtures.setData(R"(
            import QtQml
            QtObject {
                property QtObject updates: QtObject {
                    property string state: "current"
                    property string statusText: state === "staged"
                        ? "Headroom 8.4.2+test.1 is staged. Restart to apply it."
                        : "Synthetic update status"
                    property string latestVersion: "8.4.2+test.1"
                    property string updateMethod: "automatic"
                    property bool busy: state === "downloading" || state === "applying"
                    property bool canCancel: state === "downloading"
                    property bool canCheck: !busy
                    property bool canStage: state === "available"
                    property bool canRepair: false
                    property bool restartAvailable: state === "staged"
                    property int actions: 0
                    function checkForUpdates() { actions++ }
                    function stageUpdate() { actions++ }
                    function restartToApply() { actions++ }
                    function repairInstallation() { actions++ }
                    function cancel() { actions++ }
                    function openUpdateMethod() { actions++ }
                }
                property QtObject info: QtObject {
                    property string applicationVersion: "8.4.1"
                    property string serverVersion: "8.4.0"
                    property string serverStatus: "Connected"
                    property bool checkingServer: false
                    property string serverUpdateNotice: ""
                    function refreshServer() {}
                }
                property QtObject remote: QtObject {
                    property bool available: true
                    property bool busy: false
                    property bool canStart: true
                    property string state: "idle"
                    property string statusText: ""
                    property int actions: 0
                    function start() { actions++ }
                }
            }
        )", QUrl());
        services.reset(fixtures.create());
        QVERIFY2(services, qPrintable(fixtures.errorString()));
        auto updates = services->property("updates").value<QObject *>(); QVERIFY(updates);
        auto info = services->property("info").value<QObject *>(); QVERIFY(info);
        auto remote = services->property("remote").value<QObject *>(); QVERIFY(remote);
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", info);
        engine.rootContext()->setContextProperty("updateService", updates);
        engine.rootContext()->setContextProperty("remoteUpdateService", remote);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(size);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        const auto originalSettings = controller.settings();
        auto indicator = findItem(window->contentItem(), "desktopUpdateIndicator"); QVERIFY(indicator);
        auto title = findItem(window->contentItem(), "footerBrandTitle"); QVERIFY(title);
        auto logo = findItem(window->contentItem(), "notificationButton"); QVERIFY(logo);
        auto filter = findItem(window->contentItem(), "providerFilter"); QVERIFY(filter);
        auto server = findItem(window->contentItem(), "serverUpdateIndicator"); QVERIFY(server);
        auto footer = findItem(window->contentItem(), "stickyFooter"); QVERIFY(footer);
        QVERIFY(!findItem(window->contentItem(), "compactUpdateIndicator"));
        QVERIFY(!indicator->isVisible()); QVERIFY(!server->isVisible());
        const qreal footerHeightWithoutUpdates = footer->height();
        for (const QString state : {"checking", "unavailable", "current"}) {
            updates->setProperty("state", state);
            QVERIFY(!indicator->isVisible());
        }
        updates->setProperty("state", "available");
        for (const QString method : {"source", "system"}) {
            updates->setProperty("updateMethod", method);
            QVERIFY(!indicator->isVisible());
        }
        updates->setProperty("updateMethod", "automatic");

        const QList<QPair<QString, QString>> states{
            {"available", "↑ Update available"}, {"downloading", "Downloading…"},
            {"staged", "↑ Restart to update"}, {"applying", "Applying update…"},
            {"failed", "Update needs attention"}};
        for (const auto &[state, label] : states) {
            updates->setProperty("state", state);
            QTRY_VERIFY(indicator->isVisible());
            QCOMPARE(indicator->property("text").toString(), label);
            QCOMPARE(indicator->property("needsAttention").toBool(), state == "failed");
            const auto contained = [&] {
                const auto at = indicator->mapToItem(footer, QPointF());
                return at.x() >= 0 && at.y() >= 0
                    && at.x() + indicator->width() <= footer->width()
                    && at.y() + indicator->height() <= footer->height()
                    && footer->y() >= 0 && footer->y() + footer->height() <= window->height() + 1;
            };
            QTRY_VERIFY(contained());
            QTRY_VERIFY(std::abs(indicator->mapToScene(QPointF(0, indicator->height() / 2)).y()
                                - logo->mapToScene(QPointF(0, logo->height() / 2)).y()) < 1);
            QTRY_VERIFY(indicator->mapToScene(QPointF()).x() >= title->mapToScene(QPointF(title->width(), 0)).x());
            QTRY_VERIFY(indicator->mapToScene(QPointF(indicator->width(), 0)).x() <= filter->mapToScene(QPointF()).x());
            QTRY_VERIFY(indicator->mapToScene(QPointF(0, indicator->height())).y() >= logo->mapToScene(QPointF()).y());
            QTRY_VERIFY(!title->property("truncated").toBool());
        }
        updates->setProperty("state", "staged");
        updates->setProperty("latestVersion", "8.4.1");
        QCOMPARE(indicator->property("text").toString(), QString("↑ Restart to apply"));
        updates->setProperty("latestVersion", "8.4.2+test.1");
        info->setProperty("serverUpdateNotice", "Your desktop is newer than the remote server (8.4.0). Use Update server in About & Updates.");
        QTRY_VERIFY(server->isVisible());
        QCOMPARE(server->property("text").toString(), QString("↑ Server update available"));
        const auto separated = [&] {
            const QRectF desktopRect(indicator->mapToScene(QPointF()), indicator->size());
            const QRectF serverRect(server->mapToScene(QPointF()), server->size());
            return !desktopRect.intersects(serverRect) && serverRect.right() <= window->width();
        };
        QTRY_VERIFY(separated());
        const auto serverInline = [&] {
            const auto center = server->mapToScene(QPointF(0, server->height() / 2)).y();
            const auto logoCenter = logo->mapToScene(QPointF(0, logo->height() / 2)).y();
            const auto left = server->mapToScene(QPointF()).x();
            const auto right = server->mapToScene(QPointF(server->width(), 0)).x();
            return std::abs(center - logoCenter) < 1
                && left >= title->mapToScene(QPointF(title->width(), 0)).x()
                && right <= filter->mapToScene(QPointF()).x()
                && std::abs(footer->height() - footerHeightWithoutUpdates) < 1;
        };
        for (const QString desktopState : {"current", "staged"}) {
            updates->setProperty("state", desktopState);
            for (const QString serverState : {"idle", "updating", "failed"}) {
                remote->setProperty("state", serverState);
                remote->setProperty("busy", serverState == "updating");
                QTRY_VERIFY(serverInline());
                if (indicator->isVisible()) {
                    QTRY_VERIFY(separated());
                    QTRY_VERIFY(std::abs(indicator->mapToScene(QPointF(0, indicator->height()/2)).y()
                        - logo->mapToScene(QPointF(0, logo->height()/2)).y()) < 1);
                }
            }
        }
        remote->setProperty("state", "idle");
        remote->setProperty("busy", false);

        window->requestActivate();
        controller.notifications()->post("desktopUpdate", "Headroom is ready to restart", "Synthetic staged update");
        QTRY_COMPARE(controller.notifications()->unreadCount(), 0);
        auto updateHighlight = findItem(window->contentItem(), "notificationHighlight_" + indicator->objectName());
        QVERIFY(updateHighlight); QTRY_VERIFY(updateHighlight->property("flashing").toBool());

        const QString captureDir = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!captureDir.isEmpty()) {
            QDir().mkpath(captureDir);
            QTest::qWait(100);
            QVERIFY(window->grabWindow().save(QDir(captureDir).filePath(
                QString("update-footer-%1.png").arg(size.width()))));
        }
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        // Keyboard activation opens the details; it must not install or restart.
        indicator->forceActiveFocus();
        QTest::keyClick(window, Qt::Key_Space);
        QTRY_VERIFY(panel->property("opened").toBool());
        auto heading = findItem(window->contentItem(), "updatesHeading"); QVERIFY(heading);
        auto scroll = findItem(window->contentItem(), "settingsScroll"); QVERIFY(scroll);
        QTRY_VERIFY(heading->hasActiveFocus());
        const auto headingInView = [&] {
            const auto at = heading->mapToItem(scroll, QPointF());
            return at.y() >= -1 && at.y() + heading->height() <= scroll->height() + 1;
        };
        QTRY_VERIFY(headingInView());
        auto restart = findItem(window->contentItem(), "restartToApply"); QVERIFY(restart);
        QTRY_VERIFY(restart->mapToItem(scroll, QPointF()).y() >= 0);
        QTRY_VERIFY(restart->mapToItem(scroll, QPointF(0, restart->height())).y() <= scroll->height());
        auto version = findItem(window->contentItem(), "availableUpdateVersion"); QVERIFY(version);
        QVERIFY(version->isVisible());
        QCOMPARE(version->property("text").toString(), QString("Available: Headroom 8.4.2+test.1"));
        if (!captureDir.isEmpty()) {
            QTest::qWait(100);
            QVERIFY(window->grabWindow().save(QDir(captureDir).filePath(
                QString("update-details-%1.png").arg(size.width()))));
        }
        UrlCapture capture;
        QDesktopServices::setUrlHandler("https", &capture, "capture");
        auto notes = findItem(window->contentItem(), "updateReleaseNotes"); QVERIFY(notes);
        const bool openedNotes = QMetaObject::invokeMethod(notes, "clicked");
        QDesktopServices::unsetUrlHandler("https");
        QVERIFY(openedNotes);
        QCOMPARE(capture.urls, QList<QUrl>{QUrl("https://github.com/AaronFeledy/headroom/releases/tag/v8.4.2%2Btest.1")});
        QVERIFY(QMetaObject::invokeMethod(panel, "close"));
        QTRY_VERIFY(!panel->property("opened").toBool());
        // The server notice uses the same destination and never invokes SSH itself.
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier,
            server->mapToScene(QPointF(server->width() / 2, server->height() / 2)).toPoint());
        QTRY_VERIFY(panel->property("opened").toBool());
        QTRY_VERIFY(heading->hasActiveFocus());
        QTRY_VERIFY(headingInView());
        QCOMPARE(updates->property("actions").toInt(), 0);
        QCOMPARE(remote->property("actions").toInt(), 0);
        QCOMPARE(controller.settings(), originalSettings);
        updates->setProperty("state", "current");
        QVERIFY(!version->isVisible()); QVERIFY(!notes->isVisible());
        QVERIFY(QMetaObject::invokeMethod(panel, "close"));
        QTRY_VERIFY(!panel->property("opened").toBool());
        QVERIFY(!indicator->isVisible());
        info->setProperty("serverUpdateNotice", "");
        QVERIFY(!server->isVisible());
        // Ordinary settings entry should still start at the connection section.
        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool());
        const auto flickable = scroll->property("contentItem").value<QObject *>(); QVERIFY(flickable);
        QTRY_COMPARE(flickable->property("contentY").toReal(), 0.0);
    }
    void rendersOneTwoFourAndTwelveMeters() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QJsonArray providers;
        const QList<QPair<QString, int>> shapes{{"Claude", 1}, {"Codex", 2}, {"Cursor", 4}, {"Grok", 12}};
        for (const auto &[name, count] : shapes) {
            QJsonArray buckets;
            for (int i = 0; i < count; ++i) {
                buckets.append(QJsonObject{{"id", QString("meter_%1").arg(i)},
                    {"label", QString("Allowance 測定 %1").arg(i + 1)}, {"utilization", double((i * 7 + 13) % 101)},
                    {"resets_at", QDateTime::currentDateTimeUtc().addDays(7).toString(Qt::ISODate)},
                    {"status_text", i == count - 1 ? QJsonValue(QString("Status %1 / %2").arg(i + 1).arg(count)) : QJsonValue(QJsonValue::Null)}});
            }
            providers.append(QJsonObject{{"provider_name", name}, {"is_success", true}, {"error", QJsonValue::Null},
                {"needs_reauth", false}, {"reauth_command", QJsonValue::Null}, {"buckets", buckets}});
        }
        CredentialServiceOptions credentials; credentials.enabled = false;
        ControllerFixture controller(dir.filePath("settings.json"),
                              QJsonDocument(providers).toJson(QJsonDocument::Compact));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false);
        RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", false);
        engine.rootContext()->setContextProperty("startHidden", false);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window)); QTRY_COMPARE(controller.providers().size(), 4);
        auto rows = findItem(window->contentItem(), "providerRows");
        auto footer = findItem(window->contentItem(), "stickyFooter");
        QVERIFY(rows); QVERIFY(footer);
        for (const QSize size : {QSize(960, 900), window->minimumSize()}) {
            window->resize(size);
            QTRY_COMPARE(window->size(), size);
            QTest::qWait(100);
            const bool compact = window->width() < 700;
            QCOMPARE(window->property("compact").toBool(), compact);
            QVERIFY(window->width() >= window->minimumWidth());
            QVERIFY(window->height() >= window->minimumHeight());
            const auto footerContained = [&] { return footer->y() >= 0
                && footer->y() + footer->height() <= window->height() + 1; };
            QElapsedTimer footerSettle; footerSettle.start();
            while (!footerContained() && footerSettle.elapsed() < 5000) QTest::qWait(20);
            const QString footerGeometry = QString("window=%1x%2 content=%3x%4 footer@%5=%6")
                .arg(window->width()).arg(window->height()).arg(window->contentItem()->width())
                .arg(window->contentItem()->height()).arg(footer->y()).arg(footer->height());
            QVERIFY2(footerContained(), qPrintable(footerGeometry));
            for (const auto &[name, count] : shapes) {
                auto card = findItem(window->contentItem(), "providerCard_" + name); QVERIFY(card);
                for (int i = 0; i < count; ++i) {
                    auto meter = findItem(window->contentItem(), QString("meter_%1_meter_%2").arg(name).arg(i));
                    QVERIFY2(meter, qPrintable(QString("missing %1 meter %2").arg(name).arg(i)));
                    if (compact && i == 0) QTRY_COMPARE(meter->width(), meter->parentItem()->width());
                    const auto contained = [&] {
                        const auto at = meter->mapToItem(card, QPointF());
                        return at.x() >= -1 && at.y() >= -1
                            && at.x() + meter->width() <= card->width() + 2
                            && at.y() + meter->height() <= card->height() + 2;
                    };
                    QElapsedTimer settle; settle.start();
                    while (!contained() && settle.elapsed() < 5000) QTest::qWait(20);
                    const auto at = meter->mapToItem(card, QPointF());
                    const QString geometry = QString("%1/%2 window=%3x%4 content=%5x%6 card=%7x%8 meter@%9,%10=%11x%12")
                        .arg(name).arg(i).arg(window->width()).arg(window->height())
                        .arg(window->contentItem()->width()).arg(window->contentItem()->height())
                        .arg(card->width()).arg(card->height()).arg(at.x()).arg(at.y())
                        .arg(meter->width()).arg(meter->height());
                    QVERIFY2(contained(), qPrintable(geometry));
                }
            }
        }
    }
    static void loadDashboard(QQmlApplicationEngine &engine, Controller &controller, StartupService &startup, AppInfo &appInfo,
                              UpdateService &updateService, RemoteUpdateService &remoteUpdate, bool trayAvailable) {
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &appInfo);
        engine.rootContext()->setContextProperty("updateService", &updateService);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remoteUpdate);
        engine.rootContext()->setContextProperty("trayAvailable", trayAvailable);
        engine.rootContext()->setContextProperty("startHidden", trayAvailable);
        engine.rootContext()->setContextProperty("captureMode", true);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
    }
    static QString capturePath(const QTemporaryDir &dir, const QString &name) {
        const QString requested = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!requested.isEmpty()) { QDir().mkpath(requested); return QDir(requested).filePath(name); }
        return dir.filePath(name);
    }
    static void settleFrame(QQuickWindow *window) {
        QSignalSpy frame(window, &QQuickWindow::frameSwapped); window->update(); QTRY_VERIFY(!frame.isEmpty());
    }
    void staleMetersStayVisibleDuringTransientProviderFailure() {
        QTemporaryDir dir;
        const auto stamp = [](int offset) { return QDateTime::currentDateTimeUtc().addSecs(offset).toString(Qt::ISODateWithMs); };
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::snapshotWithFetchStatus(stamp(0), "epoch-a"));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto marker = findItem(window->contentItem(), "paceMarker_Claude_session"); QVERIFY(marker); QVERIFY(marker->isVisible());
        auto fill = findItem(window->contentItem(), "meterFill_Claude_session"); QVERIFY(fill);
        QCOMPARE(fill->property("color").value<QColor>(), QColor("#bd93f9"));
        const int liveAttention = window->property("attention").toInt();
        // Claude and ChatGPT fail transiently with the same credential epoch while the server stays reachable.
        controller.replaceSnapshot(TestUsage::snapshotWithFetchStatus(stamp(1), "epoch-a", {{"Claude", "transient"}, {"Codex", "transient"}}));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto meter = findItem(window->contentItem(), "meter_Claude_session");
        QVERIFY2(meter, "a transiently failed provider must keep its last successful meters on screen");
        QTRY_VERIFY(meter->isVisible());
        auto age = findItem(window->contentItem(), "providerStaleAge_Claude"); QVERIFY(age); QTRY_VERIFY(age->isVisible());
        QVERIFY2(age->property("text").toString().startsWith("Last successful reading just now"), qPrintable(age->property("text").toString()));
        auto error = findItem(window->contentItem(), "providerStaleError_Claude"); QVERIFY(error); QVERIFY(error->isVisible());
        QCOMPARE(error->property("text").toString(), QString("Request timed out"));
        auto failedTitle = findItem(window->contentItem(), "providerErrorTitle_Claude"); QVERIFY(failedTitle); QVERIFY(!failedTitle->isVisible());
        // Historical percentages and the frozen pacing estimate remain muted.
        // Warning labels and actions still wait for fresh data.
        marker = findItem(window->contentItem(), "paceMarker_Claude_session"); QVERIFY(marker); QVERIFY(marker->isVisible());
        QCOMPARE(marker->property("color").value<QColor>(), QColor("#6272a4"));
        auto pace = findItem(window->contentItem(), "paceLabel_Claude_session"); QVERIFY(pace); QVERIFY(pace->isVisible());
        QCOMPARE(pace->property("color").value<QColor>(), QColor("#b6b9d2"));
        const auto frozen = controller.displayProviders().first().toMap()["last_known_pacing"].toMap()["session"].toMap();
        QCOMPARE(meter->property("pace").toMap(), frozen);
        QCOMPARE(pace->property("text").toString(), frozen["label"].toString());
        QVERIFY(meter->property("usageDetails").toString().contains("Last known pacing"));
        auto percent = findItem(window->contentItem(), "meterPercent_Claude_session"); QVERIFY(percent);
        QCOMPARE(percent->property("color").value<QColor>(), QColor("#b6b9d2"));
        fill = findItem(window->contentItem(), "meterFill_Claude_session"); QVERIFY(fill);
        QCOMPARE(fill->property("color").value<QColor>(), QColor("#6272a4"));
        QVERIFY(fill->width() > 0);
        auto reset = findItem(window->contentItem(), "meterReset_Claude_session"); QVERIFY(reset);
        QVERIFY2(reset->property("text").toString().startsWith("Resets "), qPrintable(reset->property("text").toString()));
        auto banked = findItem(window->contentItem(), "bankedResets_Codex");
        QVERIFY(!banked || !banked->isVisible());
        auto useReset = findItem(window->contentItem(), "useBankedReset_Codex");
        QVERIFY(!useReset || !useReset->isVisible());
        // Stale cards never count as attention or health; only the raw model does.
        QCOMPARE(window->property("healthy").toInt(), 2);
        QCOMPARE(window->property("attention").toInt(), liveAttention);
        settleFrame(window);
        QVERIFY(window->grabWindow().save(capturePath(dir, "headroom-stale-wide.png")));
        window->resize(460, 860); QTRY_COMPARE(window->width(), 460); QTest::qWait(100);
        meter = findItem(window->contentItem(), "meter_Claude_session"); QVERIFY(meter);
        QTRY_COMPARE(meter->width(), meter->parentItem()->width());
        age = findItem(window->contentItem(), "providerStaleAge_Claude"); QVERIFY(age); QVERIFY(age->isVisible());
        settleFrame(window);
        QVERIFY(window->grabWindow().save(capturePath(dir, "headroom-stale-compact.png")));
        window->resize(900, 860); QTRY_COMPARE(window->width(), 900);
        // An expired sign-in is not a temporary outage: the usual sign-in card returns.
        controller.replaceSnapshot(TestUsage::snapshotWithFetchStatus(stamp(2), "epoch-a", {{"Claude", "auth"}}, {{"Claude", "expired"}}, "Sign-in expired"));
        QTRY_VERIFY(!findItem(window->contentItem(), "meter_Claude_session"));
        failedTitle = findItem(window->contentItem(), "providerErrorTitle_Claude"); QVERIFY(failedTitle); QVERIFY(failedTitle->isVisible());
        QCOMPARE(failedTitle->property("text").toString(), QString("Sign-in expired"));
        // Recovery restores live meters and clears the stale notice.
        controller.replaceSnapshot(TestUsage::snapshotWithFetchStatus(stamp(3), "epoch-a"));
        QTRY_VERIFY(findItem(window->contentItem(), "paceMarker_Claude_session") && findItem(window->contentItem(), "paceMarker_Claude_session")->isVisible());
        age = findItem(window->contentItem(), "providerStaleAge_Claude"); QVERIFY(age); QVERIFY(!age->isVisible());
        percent = findItem(window->contentItem(), "meterPercent_Claude_session"); QVERIFY(percent);
        QCOMPARE(percent->property("color").value<QColor>(), QColor("#f8f8f2"));
    }
    void refreshActionRequestsProviderRefreshThenReadsCache() {
        QTemporaryDir dir; ScriptedBackend backend; QVERIFY(backend.listen());
        QString fetchedAt = QDateTime::currentDateTimeUtc().toString(Qt::ISODateWithMs);
        backend.respond = [&](const QByteArray &request) {
            if (request.startsWith("POST /api/v1/usage/refresh ")) return httpResponse(202, R"({"status":"accepted","retry_after_seconds":15})");
            return httpResponse(200, TestUsage::snapshotWithFetchStatus(fetchedAt, "epoch-a"));
        };
        CredentialServiceOptions credentials; credentials.enabled = false;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, credentials);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", backend.url()}, {"interval", 60}, {"notifications", false}}).isEmpty());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, true);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        TrayPopup popup(window, true);
        window->resize(900, 800); popup.show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.state()["status"].toString(), QString("ready"));
        QTRY_COMPARE(controller.providers().size(), 4);
        QCOMPARE(backend.count("POST "), 0);
        const int readsBefore = backend.count("GET /api/v1/usage ");
        QTest::keyClick(window, Qt::Key_R, Qt::ControlModifier);
        // Refresh asks the server to refetch providers instead of rereading its cache.
        QTRY_COMPARE(backend.count("POST /api/v1/usage/refresh "), 1);
        const QByteArray post = backend.requests.last();
        QVERIFY(post.startsWith("POST /api/v1/usage/refresh HTTP/1.1\r\n"));
        QVERIFY(HttpAssertions::hasHeader(post, "Content-Length", "0"));
        QVERIFY(HttpAssertions::hasHeader(post, "Accept", "application/json"));
        QVERIFY(!HttpAssertions::hasHeader(post, "Authorization"));
        QTRY_VERIFY(!controller.state()["loading"].toBool());
        auto refreshAction = window->findChild<QObject *>("refreshAction"); QVERIFY(refreshAction);
        QTRY_VERIFY(!refreshAction->property("enabled").toBool());
        auto status = findItem(window->contentItem(), "footerStatus"); QVERIFY(status);
        QTRY_VERIFY2(status->property("text").toString().contains("Refresh requested"), qPrintable(status->property("text").toString()));
        settleFrame(window);
        QVERIFY(window->grabWindow().save(capturePath(dir, "headroom-refresh-requested.png")));
        QTest::keyClick(window, Qt::Key_R, Qt::ControlModifier);
        QTest::qWait(100);
        QCOMPARE(backend.count("POST /api/v1/usage/refresh "), 1);
        // The first bounded cache read follows about two seconds after acceptance.
        QTRY_VERIFY_WITH_TIMEOUT(backend.count("GET /api/v1/usage ") > readsBefore, 3500);
        QCOMPARE(backend.count("POST /api/v1/usage/refresh "), 1);
    }
    void backendOutageShowsStaleMetersWithOfflineChrome() {
        QTemporaryDir dir; ScriptedBackend backend; QVERIFY(backend.listen());
        bool reachable = true;
        backend.respond = [&](const QByteArray &) { return reachable ? httpResponse(200, TestUsage::snapshot()) : QByteArray(); };
        CredentialServiceOptions credentials; credentials.enabled = false;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, credentials);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", backend.url()}, {"interval", 60}, {"notifications", false}}).isEmpty());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.state()["status"].toString(), QString("ready"));
        QTRY_COMPARE(controller.providers().size(), 4);
        auto marker = findItem(window->contentItem(), "paceMarker_Grok_weekly"); QVERIFY(marker); QTRY_VERIFY(marker->isVisible());
        reachable = false; controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QString("offline"));
        QTRY_VERIFY(!controller.state()["loading"].toBool());
        // Every card keeps this connection's last reading, labelled, under the offline chrome.
        for (const QString name : {"Claude", "Codex", "Cursor", "Grok"}) {
            auto age = findItem(window->contentItem(), "providerStaleAge_" + name); QVERIFY2(age, qPrintable(name)); QTRY_VERIFY(age->isVisible());
            auto error = findItem(window->contentItem(), "providerStaleError_" + name); QVERIFY(error);
            QCOMPARE(error->property("text").toString(), QString("The usage server could not be reached."));
            auto card = findItem(window->contentItem(), "providerCard_" + name); QVERIFY(card);
            QTRY_COMPARE(QQmlProperty(card, "border.color").read().value<QColor>(), QColor("#ff5555"));
        }
        auto meter = findItem(window->contentItem(), "meter_Grok_weekly"); QVERIFY(meter); QVERIFY(meter->isVisible());
        marker = findItem(window->contentItem(), "paceMarker_Grok_weekly"); QVERIFY(marker); QVERIFY(marker->isVisible());
        QCOMPARE(marker->property("color").value<QColor>(), QColor("#6272a4"));
        QCOMPARE(window->property("healthy").toInt(), 0);
        auto footerBorder = findItem(window->contentItem(), "footerBorder"); QVERIFY(footerBorder);
        QTRY_COMPARE(footerBorder->property("color").value<QColor>(), QColor("#ff5555"));
        settleFrame(window);
        QVERIFY(window->grabWindow().save(capturePath(dir, "headroom-stale-outage.png")));
        reachable = true; controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QString("ready"));
        auto age = findItem(window->contentItem(), "providerStaleAge_Grok"); QVERIFY(age); QTRY_VERIFY(!age->isVisible());
        marker = findItem(window->contentItem(), "paceMarker_Grok_weekly"); QVERIFY(marker); QTRY_VERIFY(marker->isVisible());
        QCOMPARE(window->property("healthy").toInt(), 4);
    }
    void failedAndStaleCardsShowRetryTimingWhenDiagnosticsPresent() {
        QTemporaryDir dir;
        const auto now = QDateTime::currentDateTimeUtc();
        const auto fetched = now.addSecs(-16 * 60 - 5).toString(Qt::ISODateWithMs);
        const auto retryAt = now.addSecs(44 * 60).toString(Qt::ISODateWithMs);
        const QJsonObject diag{{"operation", "usage"}, {"http_status", 429},
            {"next_attempt_at", retryAt}, {"cooldown_until", retryAt}, {"cooldown_source", "retry_after"}};
        const QByteArray initial = TestUsage::snapshotWithFetchStatus(fetched, "epoch-a",
            {{"Claude", "rate_limited"}, {"Codex", "auth"}}, {{"Codex", "signed_out"}},
            QStringLiteral("Rate limited. Will retry."), {{"Claude", diag}, {"Codex", diag}});
        ControllerFixture controller(dir.filePath("settings.json"), initial);
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);

        auto claudeRetry = findItem(window->contentItem(), "providerRetryStatus_Claude");
        QVERIFY(claudeRetry);
        QTRY_VERIFY(claudeRetry->isVisible());
        QVERIFY(claudeRetry->property("text").toString().contains("Next retry"));
        // Signed-out cards show login guidance, never a retry countdown.
        auto codexRetry = findItem(window->contentItem(), "providerRetryStatus_Codex");
        QVERIFY(codexRetry);
        QVERIFY(!codexRetry->isVisible());

        // After Claude succeeds once and then fails with rate_limited, the stale card also shows the retry line.
        controller.replaceSnapshot(TestUsage::snapshotWithFetchStatus(now.addSecs(-120).toString(Qt::ISODateWithMs), "epoch-a"));
        QTRY_VERIFY(findItem(window->contentItem(), "meter_Claude_session") && findItem(window->contentItem(), "meter_Claude_session")->isVisible());
        controller.replaceSnapshot(TestUsage::snapshotWithFetchStatus(fetched, "epoch-a",
            {{"Claude", "rate_limited"}}, {}, QStringLiteral("Rate limited. Will retry."), {{"Claude", diag}}));
        auto staleRetry = findItem(window->contentItem(), "providerStaleRetry_Claude");
        QVERIFY(staleRetry);
        QTRY_VERIFY(staleRetry->isVisible());
        QVERIFY(staleRetry->property("text").toString().contains("Next retry"));
    }
private:
    struct RowEdit {
        QString presence, auth, command, url;
        bool failed = false;
    };
    // Synthetic snapshot with per-row presence/auth overrides. Real absent rows
    // are failed, so a visibility bug would surface as an error card.
    static QByteArray payloadWith(const QHash<QString, RowEdit> &edits, bool zeroUsage = false) {
        auto rows = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        for (int i = 0; i < rows.size(); ++i) {
            auto row = rows[i].toObject();
            const QString name = row[QStringLiteral("provider_name")].toString();
            if (zeroUsage) {
                auto buckets = row[QStringLiteral("buckets")].toArray();
                for (int b = 0; b < buckets.size(); ++b) {
                    auto bucket = buckets[b].toObject();
                    bucket[QStringLiteral("utilization")] = 0; buckets[b] = bucket;
                }
                row[QStringLiteral("buckets")] = buckets;
            }
            if (edits.contains(name)) {
                const auto edit = edits.value(name);
                if (!edit.presence.isEmpty()) row[QStringLiteral("account_presence")] = edit.presence;
                if (!edit.auth.isEmpty()) row[QStringLiteral("auth")] = QJsonObject{
                    {QStringLiteral("state"), edit.auth},
                    {QStringLiteral("source"), QJsonObject{{QStringLiteral("kind"), QStringLiteral("cli")},
                        {QStringLiteral("name"), QStringLiteral("Sample CLI")}}},
                    {QStringLiteral("sign_in_command"), edit.command},
                    {QStringLiteral("sign_in_url"), edit.url},
                    {QStringLiteral("accepts_browser_credentials"), name == QStringLiteral("Cursor")},
                    {QStringLiteral("checked"), QJsonArray{}}};
                if (edit.failed) {
                    row[QStringLiteral("is_success")] = false;
                    row[QStringLiteral("error")] = QStringLiteral("Not signed in");
                    row[QStringLiteral("needs_reauth")] = true;
                    row[QStringLiteral("buckets")] = QJsonArray{};
                }
            }
            rows[i] = row;
        }
        return QJsonDocument(rows).toJson();
    }

private slots:
    void absentProvidersLeaveTheBoardButStayForIpcAndCredentials() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QHash<QString, RowEdit> edits{
            {QStringLiteral("Claude"), {"absent", "signed_out", "claude auth login", {}, true}},
            {QStringLiteral("Cursor"), {"absent", "signed_out", "cursor-agent login", {}, true}}};
        ControllerFixture controller(dir.filePath("settings.json"), payloadWith(edits, true));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        QVERIFY(findItem(window->contentItem(), "providerCard_Codex"));
        QVERIFY(findItem(window->contentItem(), "providerCard_Grok"));
        QTRY_VERIFY(!findItem(window->contentItem(), "providerCard_Claude"));
        QVERIFY(!findItem(window->contentItem(), "providerCard_Cursor"));
        QCOMPARE(controller.visibleProviders().size(), 2);
        QCOMPARE(controller.displayProviders().size(), 2);
        QCOMPARE(controller.primary(), QStringLiteral("Codex"));
        QCOMPARE(window->property("healthy").toInt(), 2);
        QCOMPARE(window->property("attention").toInt(), 0);
        QCOMPARE(window->property("concernLevel").toInt(), 0);
        // The IPC reply and CredentialService::consider read providers(): the
        // Cursor browser sign-in push still sees its signed-out absent row.
        QVariantMap absentCursor, absentClaude;
        for (const auto &value : controller.providers()) {
            const auto row = value.toMap();
            if (row[QStringLiteral("provider_name")] == QStringLiteral("Cursor")) absentCursor = row;
            if (row[QStringLiteral("provider_name")] == QStringLiteral("Claude")) absentClaude = row;
        }
        QCOMPARE(absentClaude.value(QStringLiteral("account_presence")).toString(), QStringLiteral("absent"));
        QCOMPARE(absentCursor.value(QStringLiteral("auth")).toMap().value(QStringLiteral("state")).toString(), QStringLiteral("signed_out"));
        QVERIFY(absentCursor.value(QStringLiteral("auth")).toMap().value(QStringLiteral("accepts_browser_credentials")).toBool());
        // The filter menu offers only visible providers.
        auto filterButton = findItem(window->contentItem(), "providerFilter"); QVERIFY(filterButton);
        QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier,
                          filterButton->mapToScene(QPointF(filterButton->width() / 2, filterButton->height() / 2)).toPoint());
        auto filterMenu = window->findChild<QObject *>("providerFilterMenu"); QVERIFY(filterMenu);
        QTRY_VERIFY(filterMenu->property("opened").toBool());
        QCOMPARE(filterMenu->property("count").toInt(), 3);
        QQuickItem *firstChoice = nullptr;
        QVERIFY(QMetaObject::invokeMethod(filterMenu, "itemAt", Q_RETURN_ARG(QQuickItem *, firstChoice), Q_ARG(int, 1)));
        QVERIFY(firstChoice);
        QCOMPARE(firstChoice->property("text").toString(), QStringLiteral("ChatGPT"));
        QVERIFY(QMetaObject::invokeMethod(filterMenu, "close"));
        }

    void emptyAccountsStateShowsCommandsAndSettingsProviders() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QString settingsPath = dir.filePath("settings.json");
        QFile settings(settingsPath); QVERIFY(settings.open(QIODevice::WriteOnly));
        QVERIFY(settings.write(QByteArrayLiteral("{\"schemaVersion\":1,\"connectionMode\":\"local\",\"hiddenProviders\":[\"Codex\"]}")) > 0);
        settings.close();
        const QHash<QString, RowEdit> edits{
            {QStringLiteral("Claude"), {"absent", "signed_out", "claude auth login", "http://cursor.com/login", true}},
            {QStringLiteral("Codex"), {"", "signed_out", "codex login", {}, true}},
            {QStringLiteral("Cursor"), {"absent", "signed_out", "cursor-agent login", "https://cursor.com/login", true}},
            {QStringLiteral("Grok"), {"absent", "signed_out", "grok login", {}, true}}};
        ControllerFixture controller(settingsPath, payloadWith(edits));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        QCOMPARE(controller.visibleProviders().size(), 0);
        const auto statuses = controller.providerStatus();
        QCOMPARE(statuses.size(), 4);
        QCOMPARE(statuses[0].toMap()["status"].toString(), QString("not_found"));
        QCOMPARE(statuses[1].toMap()["status"].toString(), QString("needs_sign_in"));
        auto panelItem = findItem(window->contentItem(), "emptyAccountsPanel"); QVERIFY(panelItem);
        QTRY_VERIFY(panelItem->isVisible());
        QVERIFY(!findItem(window->contentItem(), "providerCard_Codex"));
        auto title = findItem(window->contentItem(), "emptyAccountsTitle"); QVERIFY(title);
        QCOMPARE(title->property("text").toString(), QStringLiteral("No AI accounts found yet"));
        auto body = findItem(window->contentItem(), "emptyAccountsBody"); QVERIFY(body);
        QVERIFY(body->property("text").toString().contains("on this computer"));
        QVERIFY(findItem(window->contentItem(), "emptyProvider_Claude"));
        QCOMPARE(findItem(window->contentItem(), "emptyProviderCommand_Claude")->property("text").toString(),
                 QStringLiteral("claude auth login"));
        QVERIFY(!findItem(window->contentItem(), "emptyProvider_Codex"));
        QVERIFY(findItem(window->contentItem(), "emptyProviderOpen_Cursor")->isVisible());
        QVERIFY(!findItem(window->contentItem(), "emptyProviderOpen_Claude")->isVisible());
        // A row with a command needs no further instructions here.
        QVERIFY(!findItem(window->contentItem(), "emptyProviderConnect_Claude")->isVisible());
        auto hidden = findItem(window->contentItem(), "emptyProvidersHidden"); QVERIFY(hidden);
        QVERIFY(hidden->isVisible());
        QCOMPARE(hidden->property("text").toString(), QStringLiteral("1 hidden · Show in Settings"));
        settleFrame(window);
        QVERIFY(window->grabWindow().save(capturePath(dir, "headroom-empty-accounts.png")));
        QGuiApplication::clipboard()->clear();
        QVERIFY(QMetaObject::invokeMethod(findItem(window->contentItem(), "emptyProviderCopy_Claude"), "clicked"));
        QCOMPARE(QGuiApplication::clipboard()->text(), QStringLiteral("claude auth login"));
        QVERIFY(QMetaObject::invokeMethod(hidden, "clicked"));
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QTRY_VERIFY(panel->property("opened").toBool());
        // The hidden-cards button lands on Providers, not at the top of Settings.
        auto providersHeading = findItem(window->contentItem(), "providersHeading"); QVERIFY(providersHeading);
        QTRY_VERIFY(providersHeading->hasActiveFocus());
        const qreal providersTop = providersHeading->parentItem()->y();
        QVERIFY(providersTop > 0);
        QTRY_COMPARE(window->findChild<QObject *>("settingsScroll")->property("contentItem").value<QObject *>()
                         ->property("contentY").toReal(), providersTop);
        auto hint = findItem(window->contentItem(), "providersHint"); QVERIFY(hint);
        QCOMPARE(hint->property("text").toString(),
                 QStringLiteral("Headroom shows a card for each provider it finds a sign-in for."));
        QVERIFY(!findItem(window->contentItem(), "providersConnectHint")->isVisible());
        auto claudeStatus = findItem(window->contentItem(), "providerSettingStatus_Claude"); QVERIFY(claudeStatus);
        QCOMPARE(claudeStatus->property("text").toString(), QStringLiteral("Not found"));
        QVERIFY(!findItem(window->contentItem(), "providerSettingHide_Claude")->isVisible());
        QVERIFY(!controller.hideProvider("Claude"));
        QCOMPARE(findItem(window->contentItem(), "providerSettingCommand_Claude")->property("text").toString(),
                 QStringLiteral("claude auth login"));
        // Settings has no Open link for Claude, so its row also says where to run the command.
        auto claudeConnect = findItem(window->contentItem(), "providerSettingConnect_Claude"); QVERIFY(claudeConnect);
        QVERIFY(claudeConnect->isVisible());
        QVERIFY(claudeConnect->property("text").toString().split('\n').contains(QStringLiteral("Run claude auth login on this computer.")));
        auto codexStatus = findItem(window->contentItem(), "providerSettingStatus_Codex"); QVERIFY(codexStatus);
        QCOMPARE(codexStatus->property("text").toString(), QStringLiteral("Needs sign-in\nHidden until you sign in"));
        auto show = findItem(window->contentItem(), "providerSettingShow_Codex"); QVERIFY(show);
        QVERIFY(show->isVisible());
        QVERIFY(findItem(window->contentItem(), "providerSettingOpen_Cursor")->isVisible());
        auto settingsScroll = window->findChild<QObject *>("settingsScroll"); QVERIFY(settingsScroll);
        auto flickable = settingsScroll->property("contentItem").value<QObject *>(); QVERIFY(flickable);
        auto codexRow = findItem(window->contentItem(), "providerSetting_Codex"); QVERIFY(codexRow);
        flickable->setProperty("contentY", qMax(0.0, codexRow->y() - 140)); QTest::qWait(50);
        settleFrame(window);
        QVERIFY(window->grabWindow().save(capturePath(dir, "headroom-settings-providers.png")));
        QVERIFY(QMetaObject::invokeMethod(show, "clicked"));
        QTRY_VERIFY(findItem(window->contentItem(), "providerCard_Codex"));
        QTRY_VERIFY(SettingsService(settingsPath, false).value().hiddenProviders.isEmpty());
        // The Repeater rebuilds its delegates on the visibility change.
        QTRY_VERIFY(findItem(window->contentItem(), "providerSettingStatus_Codex"));
        QCOMPARE(findItem(window->contentItem(), "providerSettingStatus_Codex")->property("text").toString(),
                 QStringLiteral("Needs sign-in"));
        QVERIFY(findItem(window->contentItem(), "providerSettingHide_Codex")->isVisible());
        QVERIFY(QMetaObject::invokeMethod(panel, "close"));
    }

    void signedInCardStaysHiddenUntilShownFromSettings() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto path = dir.filePath("settings.json");
        const auto signedIn = payloadWith({{QStringLiteral("Claude"), {"present", "signed_in", {}, {}}}});
        {
            ControllerFixture controller(path, signedIn);
            StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
            AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
            QQmlApplicationEngine engine;
            loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
            QVERIFY(!engine.rootObjects().isEmpty());
            auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
            window->resize(900, 860);
            QVERIFY(QTest::qWaitForWindowExposed(window));
            QTRY_VERIFY(findItem(window->contentItem(), "providerCard_Claude"));
            auto header = findItem(window->contentItem(), "providerHeader_Claude"); QVERIFY(header);
            auto menu = header->findChild<QObject *>("providerMenu_Claude"); QVERIFY(menu);
            QTest::mouseClick(window, Qt::RightButton, Qt::NoModifier,
                              header->mapToScene(QPointF(header->width() / 2, header->height() / 2)).toPoint());
            QTRY_VERIFY(menu->property("opened").toBool());
            QQuickItem *hide = nullptr;
            QVERIFY(QMetaObject::invokeMethod(menu, "itemAt", Q_RETURN_ARG(QQuickItem *, hide), Q_ARG(int, 1)));
            QVERIFY(hide); QCOMPARE(hide->objectName(), QString("providerMenuHide_Claude"));

            QSignalSpy notices(controller.notifications(), &Notifications::desktopNotification);
            QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier,
                              hide->mapToScene(QPointF(hide->width() / 2, hide->height() / 2)).toPoint());
            QTRY_VERIFY(!findItem(window->contentItem(), "providerCard_Claude"));
            QCOMPARE(notices.size(), 1);
            QVERIFY(notices.first()[1].toString().contains("usage alerts and reminders are off"));
            SettingsService saved(path, false);
            QCOMPARE(saved.value().pinnedHiddenProviders, QStringList{"Claude"});
            QVERIFY(saved.value().hiddenProviders.isEmpty());
            controller.replaceSnapshot(signedIn);
            QVERIFY(!findItem(window->contentItem(), "providerCard_Claude"));
        }
        ControllerFixture restarted(path, signedIn);
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, restarted, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(restarted.visibleProviders().size(), 3);
        QVERIFY(!findItem(window->contentItem(), "providerCard_Claude"));
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool());
        auto status = findItem(window->contentItem(), "providerSettingStatus_Claude"); QVERIFY(status);
        QCOMPARE(status->property("text").toString(), QString("Connected\nHidden"));
        auto show = findItem(window->contentItem(), "providerSettingShow_Claude"); QVERIFY(show);
        QVERIFY(show->isVisible());
        QVERIFY(QMetaObject::invokeMethod(show, "clicked"));
        QTRY_VERIFY(findItem(window->contentItem(), "providerCard_Claude"));
        QVERIFY(SettingsService(path, false).value().pinnedHiddenProviders.isEmpty());

        auto hide = findItem(window->contentItem(), "providerSettingHide_Claude"); QVERIFY(hide);
        QVERIFY(hide->isVisible());
        QVERIFY(QMetaObject::invokeMethod(hide, "clicked"));
        QTRY_VERIFY(!findItem(window->contentItem(), "providerCard_Claude"));
    }

    void showClearsBothHidesByKeyAfterRowVanishes() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto path = dir.filePath("settings.json");
        QFile file(path); QVERIFY(file.open(QIODevice::WriteOnly));
        QVERIFY(file.write(R"({"schemaVersion":1,"hiddenProviders":["Claude:work","Claude:old"],"pinnedHiddenProviders":["Claude:work","Muse"]})") > 0);
        file.close();
        auto snapshot = QJsonDocument::fromJson(TestUsage::snapshot()).array();
        auto account = snapshot[0].toObject();
        account["provider_name"] = "Claude (Work)";
        account["provider_type"] = "Claude";
        account["account"] = QJsonObject{{"id", "work"}, {"label", "Work"}};
        snapshot.append(account);
        const auto present = QJsonDocument(snapshot).toJson();
        ControllerFixture controller(path, present);
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 5);
        const auto checkStatuses = [&](const QStringList &keys) {
            const auto entries = controller.providerStatus();
            QCOMPARE(entries.size(), keys.size());
            for (qsizetype i = 0; i < keys.size(); ++i) {
                const auto entry = entries[i].toMap();
                QCOMPARE(entry["row_key"].toString(), keys[i]);
                QCOMPARE(entry["status"].toString(), QString("connected"));
            }
        };
        checkStatuses({"Claude", "Codex", "Cursor", "Grok", "Claude:work"});
        QCOMPARE(controller.visibleProviders().size(), 4);

        controller.replaceSnapshot(TestUsage::snapshot());
        QCOMPARE(controller.providers().size(), 4);
        checkStatuses({"Claude", "Codex", "Cursor", "Grok"});
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool());
        auto missing = findItem(window->contentItem(), "providerSettingsMissingList"); QVERIFY(missing);
        QVERIFY(missing->isVisible());
        for (const QString key : {"Claude:work", "Claude:old", "Muse"}) {
            auto show = findItem(window->contentItem(), "providerSettingShow_" + key); QVERIFY(show);
            QVERIFY(show->isVisible());
            QVERIFY(QMetaObject::invokeMethod(show, "clicked"));
            QTRY_VERIFY(!findItem(window->contentItem(), "providerSettingShow_" + key));
        }
        QTRY_VERIFY(!missing->isVisible());
        SettingsService saved(path, false);
        QVERIFY(saved.value().pinnedHiddenProviders.isEmpty());
        QVERIFY(saved.value().hiddenProviders.isEmpty());
        controller.replaceSnapshot(present);
        QCOMPARE(controller.visibleProviders().size(), 5);
    }

    void hideCardPersistsNotifiesAndReturnsWhenSignedInAgain() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const QHash<QString, RowEdit> edits{
            {QStringLiteral("Claude"), {"", "signed_out", "claude auth login", {}, true}}};
        ControllerFixture controller(dir.filePath("settings.json"), payloadWith(edits));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 860);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);
        QVERIFY(findItem(window->contentItem(), "providerCard_Claude"));
        auto hide = findItem(window->contentItem(), "providerHide_Claude"); QVERIFY(hide);
        QVERIFY(hide->isVisible());
        QQmlExpression description(qmlContext(hide), hide, "Accessible.description");
        QCOMPARE(description.evaluate().toString(), QStringLiteral("Hide this card until you sign in again"));
        QSignalSpy notices(controller.notifications(), &Notifications::desktopNotification);
        QVERIFY(QMetaObject::invokeMethod(hide, "clicked"));
        QTRY_VERIFY(!findItem(window->contentItem(), "providerCard_Claude"));
        QCOMPARE(SettingsService(controller.settingsPath(), false).value().hiddenProviders, QStringList{"Claude"});
        QCOMPARE(controller.providers().size(), 4);
        QCOMPARE(controller.visibleProviders().size(), 3);
        bool notified = false;
        for (const auto &arguments : notices) {
            if (arguments.value(0).toString() == QStringLiteral("Claude hidden")) {
                QCOMPARE(arguments.value(1).toString(),
                         QStringLiteral("It comes back when you sign in again. You can show it from Settings."));
                notified = true;
            }
        }
        QVERIFY(notified);
        controller.notifications()->present();
        auto popup = window->findChild<QObject *>("notificationPopup"); QVERIFY(popup);
        QVERIFY(QMetaObject::invokeMethod(popup, "open"));
        QTRY_VERIFY(popup->property("opened").toBool());
        settleFrame(window);
        QVERIFY(window->grabWindow().save(capturePath(dir, "headroom-hidden-notice.png")));
        QVERIFY(QMetaObject::invokeMethod(popup, "close"));
        // A signed-in row is no longer hidden, and the change is saved and logged.
        controller.replaceSnapshot(payloadWith({
            {QStringLiteral("Claude"), {"", "signed_in", {}, {}, false}}}));
        QTRY_VERIFY(findItem(window->contentItem(), "providerCard_Claude"));
        QVERIFY(SettingsService(controller.settingsPath(), false).value().hiddenProviders.isEmpty());
        QVERIFY(controller.diagnosticText().contains(QStringLiteral("signed in again")));
    }

    void settingsProvidersAskForAConnectionUntilReady_data() {
        QTest::addColumn<bool>("savedHide");
        QTest::newRow("no saved hides") << false;
        QTest::newRow("saved hide without a connection") << true;
    }
    void settingsProvidersAskForAConnectionUntilReady() {
        QFETCH(bool, savedHide);
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto path = dir.filePath("settings.json");
        if (savedHide) QVERIFY(SettingsService(path, false).savePinnedHiddenProviders({"Claude"}).isEmpty());
        Controller controller(path, nullptr, false, {},
                              TestUsage::disabledCredentials(), {}, false);
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QCOMPARE(controller.state().value(QStringLiteral("status")).toString(), QStringLiteral("setup"));
        auto panel = window->findChild<QObject *>("settingsPanel"); QVERIFY(panel);
        QVERIFY(QMetaObject::invokeMethod(panel, "open"));
        QTRY_VERIFY(panel->property("opened").toBool());
        auto connectHint = findItem(window->contentItem(), "providersConnectHint"); QVERIFY(connectHint);
        QVERIFY(connectHint->isVisible());
        QCOMPARE(connectHint->property("text").toString(), QStringLiteral("Connect to a server to see its providers."));
        auto reported = findItem(window->contentItem(), "providerSettingsList"); QVERIFY(reported);
        QVERIFY(!reported->isVisible());
        QVERIFY(controller.providerStatus().isEmpty());
        auto list = findItem(window->contentItem(), "providerSettingsMissingList"); QVERIFY(list);
        QCOMPARE(list->isVisible(), savedHide);
        if (savedHide) {
            auto show = findItem(window->contentItem(), "providerSettingShow_Claude"); QVERIFY(show);
            QVERIFY(show->isVisible());
            QVERIFY(QMetaObject::invokeMethod(show, "clicked"));
            QTRY_VERIFY(!list->isVisible());
            QVERIFY(SettingsService(path, false).value().pinnedHiddenProviders.isEmpty());
        }
        QVERIFY(QMetaObject::invokeMethod(panel, "close"));
    }

private:
    // The dashboard around one controller, with Settings reachable by name.
    struct Board {
        StartupService startup;
        AppInfo appInfo; UpdateService updateService{false}; RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        QQuickWindow *window = nullptr;
        QObject *settings = nullptr;
        Board(Controller &controller, const QTemporaryDir &dir, QSize size = QSize(539, 940))
            : startup(dir.path(), QCoreApplication::applicationFilePath(), false) {
            loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
            if (engine.rootObjects().isEmpty()) return;
            window = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
            window->resize(size);
            settings = window->findChild<QObject *>("settingsPanel");
        }
        QQuickItem *item(const QString &name) const { return findItem(window->contentItem(), name); }
        QString text(const QString &name) const {
            auto found = item(name);
            return found ? found->property("text").toString() : QStringLiteral("<no item %1>").arg(name);
        }
        bool shows(const QString &name) const { auto found = item(name); return found && found->isVisible(); }
        QQuickItem *settingsFlickable() const {
            return window->findChild<QObject *>("settingsScroll")->property("contentItem").value<QQuickItem *>();
        }
        bool openProviders() const {
            return QMetaObject::invokeMethod(settings, "openProviders")
                && QTest::qWaitFor([this] { return settings->property("opened").toBool() && item("providersHeading")->hasActiveFocus(); });
        }
        // The scroll area an item sits in: Settings, or the dashboard behind it.
        static QQuickItem *scrollAreaOf(QQuickItem *item) {
            auto area = item->parentItem();
            while (area && !area->inherits("QQuickFlickable")) area = area->parentItem();
            return area;
        }
        // Scrolls so the item sits `margin` below the top of its scroll area, as far as the content allows.
        void scrollTo(QQuickItem *target, qreal margin) const {
            settleFrame(window); // Rows that just appeared have no position until the layout runs.
            auto flickable = scrollAreaOf(target);
            const qreal top = target->mapToItem(flickable->property("contentItem").value<QQuickItem *>(), QPointF()).y();
            const qreal furthest = qMax(0.0, flickable->property("contentHeight").toReal() - flickable->height());
            flickable->setProperty("contentY", qBound(0.0, top - margin, furthest));
        }
        // Brings a control into view, then clicks it with the mouse.
        bool click(const QString &name) const {
            auto target = item(name);
            if (!target || !target->isVisible()) return false;
            scrollTo(target, 60);
            const QPointF center = target->mapToScene(QPointF(target->width() / 2, target->height() / 2));
            auto flickable = scrollAreaOf(target);
            if (!flickable->mapRectToScene(flickable->boundingRect()).contains(center)) return false;
            QTest::mouseClick(window, Qt::LeftButton, Qt::NoModifier, center.toPoint());
            return true;
        }
        // Saves the window at its default width, where Settings is 480 wide, and at the narrowest
        // compact width. With Settings open, `anchor` names the item to scroll to first.
        void capture(const QTemporaryDir &dir, const QString &name, const QString &anchor = {}) const {
            const QSize restored = window->size();
            for (const QSize size : {QSize(539, restored.height()), QSize(460, 700)}) {
                window->resize(size);
                QTRY_COMPARE(window->size(), size);
                if (!anchor.isEmpty()) scrollTo(item(anchor), 8);
                settleFrame(window);
                QVERIFY(window->grabWindow().save(capturePath(dir, QStringLiteral("%1-%2.png").arg(name).arg(size.width()))));
            }
            window->resize(restored);
            QTRY_COMPARE(window->size(), restored);
        }
    };
    static inline const QStringList everyProvider{"claude", "codex", "cursor", "grok", "opencodego", "musecode", "antigravity", "muse"};
    static QJsonObject directoryWithOff(const QStringList &off) {
        auto directory = TestProviders::directory();
        for (const auto &id : everyProvider)
            directory = patchedDirectory(directory, id, {{"enabled", !off.contains(id)}});
        return directory;
    }
    static QByteArray accountRows() {
        auto rows = QJsonDocument::fromJson(payloadWith({
            {QStringLiteral("Codex"), {"present", "signed_out", "codex login", {}, true}},
            {QStringLiteral("Cursor"), {"absent", "signed_out", "cursor-agent login", "https://cursor.com/login", true}}})).array();
        auto work = rows[0].toObject();
        work["provider_name"] = "Claude (Work)"; work["provider_type"] = "Claude";
        work["account"] = QJsonObject{{"id", "work"}, {"label", "Work"}};
        rows.append(work);
        return QJsonDocument(rows).toJson();
    }
    static void connectRemote(Controller &controller, const ProviderBackend &server) {
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", server.url()}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
    }

private slots:
    void readyBoardWithoutCardsSaysWhy_data() {
        QTest::addColumn<QByteArray>("payload"); QTest::addColumn<bool>("directory"); QTest::addColumn<QStringList>("off");
        QTest::addColumn<QStringList>("pinned"); QTest::addColumn<QString>("title"); QTest::addColumn<QString>("action");
        QTest::addColumn<QString>("offLine");
        const RowEdit absent{"absent", "signed_out", "sample login", {}, true};
        const QByteArray noAccounts = payloadWith({{QStringLiteral("Claude"), absent}, {QStringLiteral("Codex"), absent},
            {QStringLiteral("Cursor"), absent}, {QStringLiteral("Grok"), absent}});
        QTest::newRow("every-provider-off") << QByteArray("[]") << true << everyProvider << QStringList{}
            << "No providers are turned on" << "Manage providers" << QString();
        QTest::newRow("first-reading-pending") << QByteArray("[]") << true << QStringList{"antigravity", "muse"} << QStringList{}
            << "Getting the first reading" << "Manage providers" << QString();
        QTest::newRow("no-account-found") << noAccounts << true << QStringList{"musecode", "antigravity", "muse"} << QStringList{}
            << "No AI accounts found yet" << "Manage providers" << "3 more are off";
        QTest::newRow("no-account-found-older-server") << noAccounts << false << QStringList{} << QStringList{}
            << "No AI accounts found yet" << "Manage providers" << QString();
        QTest::newRow("every-card-hidden") << TestUsage::snapshot() << false << QStringList{}
            << QStringList{"Claude", "Codex", "Cursor", "Grok"} << "All cards are hidden" << "Show cards in Settings" << QString();
    }
    void readyBoardWithoutCardsSaysWhy() {
        QFETCH(QByteArray, payload); QFETCH(bool, directory); QFETCH(QStringList, off); QFETCH(QStringList, pinned);
        QFETCH(QString, title); QFETCH(QString, action); QFETCH(QString, offLine);
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto path = dir.filePath("settings.json");
        if (!pinned.isEmpty()) QVERIFY(SettingsService(path, false).savePinnedHiddenProviders(pinned).isEmpty());
        ControllerFixture controller(path, payload);
        controller.refresh();
        if (directory) QVERIFY(controller.injectProviderDirectory(directoryWithOff(off)));
        // Short enough that Settings has to scroll to reach Providers.
        Board board(controller, dir, QSize(539, 600)); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QCOMPARE(controller.visibleProviders().size(), 0);
        QTRY_VERIFY(board.shows("emptyAccountsPanel"));
        QVERIFY(!board.shows("connectionPlaceholder"));
        QCOMPARE(board.text("emptyAccountsTitle"), title);
        board.capture(dir, QStringLiteral("empty-%1").arg(QTest::currentDataTag()));
        QCOMPARE(board.shows("emptyProvider_Claude"), title == QStringLiteral("No AI accounts found yet"));
        QCOMPARE(board.shows("emptyProvidersOff"), !offLine.isEmpty());
        if (!offLine.isEmpty()) QCOMPARE(board.text("emptyProvidersOff"), offLine);
        QCOMPARE(board.text("emptyManageProviders"), action);
        QVERIFY(board.click("emptyManageProviders"));
        QTRY_VERIFY(board.settings->property("opened").toBool());
        // Settings opens scrolled to Providers, with its heading focused.
        auto heading = board.item("providersHeading"); QVERIFY(heading);
        QTRY_VERIFY(heading->hasActiveFocus());
        const qreal sectionTop = heading->parentItem()->y();
        QVERIFY(sectionTop > 0);
        QTRY_COMPARE(board.settingsFlickable()->property("contentY").toReal(), sectionTop);
    }

    void readyBoardWithoutRowsWaitsForTheProviderList_data() {
        QTest::addColumn<int>("status"); QTest::addColumn<QString>("title");
        QTest::newRow("every-provider-off") << 200 << "No providers are turned on";
        QTest::newRow("older-server") << 404 << "No providers enabled";
    }
    void readyBoardWithoutRowsWaitsForTheProviderList() {
        QFETCH(int, status); QFETCH(QString, title);
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.usage = "[]";
        server.directory = directoryWithOff(everyProvider);
        server.holdDirectory = true;
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", server.url()}, {"notifications", false}}).isEmpty());
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        // Connected with no rows, and the server hasn't said yet which providers it has.
        QTRY_VERIFY(server.directoryHeld());
        QCOMPARE(controller.state().value(QStringLiteral("status")).toString(), QStringLiteral("ready"));
        QCOMPARE(controller.providersCapability(), QStringLiteral("unknown"));
        QTRY_COMPARE(board.text("connectionTitle"), QStringLiteral("Checking your providers"));
        QVERIFY(board.shows("connectionPlaceholder"));
        QVERIFY(board.shows("connectingIndicator"));
        QVERIFY(!board.shows("connectionAction"));
        QVERIFY(!board.shows("emptyAccountsPanel"));
        board.capture(dir, "empty-checking-providers");

        server.directoryStatus = status;
        server.releaseDirectory();
        const bool listed = status == 200;
        QTRY_COMPARE(board.text(listed ? "emptyAccountsTitle" : "connectionTitle"), title);
        QCOMPARE(board.shows("emptyAccountsPanel"), listed);
        QCOMPARE(board.shows("connectionPlaceholder"), !listed);
        // Only a server that can't list its providers keeps the connection action.
        QCOMPARE(board.shows("connectionAction"), !listed);
        QVERIFY(!board.shows("connectingIndicator"));
        board.capture(dir, QStringLiteral("empty-after-check-%1").arg(QTest::currentDataTag()));
    }

    void settingsListsEveryProviderWithItsSwitchAndStatus() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QVERIFY(SettingsService(dir.filePath("settings.json"), false).savePinnedHiddenProviders({"Grok"}).isEmpty());
        ControllerFixture controller(dir.filePath("settings.json"), accountRows());
        controller.refresh();
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        // Until the server lists its providers, a row is only a status.
        QCOMPARE(board.text("providerSettingStatus_Claude"), QStringLiteral("Connected"));
        QVERIFY(!board.shows("providerSettingEnabled_Claude"));
        QVERIFY(!board.item("providerSetting_Muse"));
        QCOMPARE(controller.providersCapability(), QStringLiteral("unknown"));
        QVERIFY(!board.shows("providersAppliesNow"));
        QVERIFY(controller.injectProviderDirectory(TestProviders::directory()));
        // The switches act at once, unlike the rest of Settings, so the list says so.
        QTRY_VERIFY(board.shows("providersAppliesNow"));
        QCOMPARE(board.text("providersAppliesNow"), QStringLiteral("Turning a provider on or off applies right away."));
        struct Row { QString name, label, status; bool toggle, on, hide; };
        const QList<Row> rows{
            {"Claude", "Claude", "Connected", true, true, true}, {"Codex", "ChatGPT", "Needs sign-in", true, true, true},
            {"Cursor", "Cursor", "Not found", true, true, false}, {"Grok", "Grok", "Connected\nHidden", true, true, false},
            {"OpenCodeGo", "OpenCode Go", "Waiting for a reading", true, true, false},
            {"MuseCode", "Muse Code", "Waiting for a reading", true, true, false},
            {"Antigravity", "Antigravity", "Off", true, false, false}, {"Muse", "Muse", "Off", true, false, false},
            {"Claude (Work)", "Claude (Work)", "Connected", false, false, true}};
        QTRY_VERIFY(board.shows("providerSetting_Claude (Work)") && board.shows("providerSetting_Muse"));
        settleFrame(board.window);
        qreal previousTop = -1;
        for (const auto &row : rows) {
            QVERIFY2(board.shows("providerSetting_" + row.name), qPrintable(row.name));
            QCOMPARE(board.text("providerSettingStatus_" + row.name), row.status);
            QCOMPARE(board.shows("providerSettingEnabled_" + row.name), row.toggle);
            if (row.toggle) {
                auto toggle = board.item("providerSettingEnabled_" + row.name);
                QCOMPARE(toggle->property("text").toString(), row.label);
                QCOMPARE(toggle->property("checked").toBool(), row.on);
                QVERIFY(toggle->isEnabled());
            }
            QCOMPARE(board.shows("providerSettingHide_" + row.name), row.hide);
            const qreal top = board.item("providerSetting_" + row.name)->y();
            QVERIFY2(top > previousTop, qPrintable(row.name));
            previousTop = top;
        }
        QVERIFY(board.shows("providerSettingShow_Grok"));
        // Sign-in help sits under the rows that need it, and nowhere else.
        QCOMPARE(board.text("providerSettingCommand_Codex"), QStringLiteral("codex login"));
        QVERIFY(board.shows("providerSettingCommand_Codex"));
        QVERIFY(board.shows("providerSettingOpen_Cursor"));
        QVERIFY(!board.shows("providerSettingCommand_Claude"));
        QVERIFY(!board.shows("providerSettingCommand_Muse"));
        QVERIFY(!board.shows("providersUpdateHint"));
        QVERIFY(!board.shows("providersSharedNote"));
        board.capture(dir, "settings-providers", "providersHeading");
    }

    void serverWithoutProviderSettingsShowsAHintInsteadOfSwitches_data() {
        QTest::addColumn<int>("status"); QTest::addColumn<QString>("code"); QTest::addColumn<QString>("hint");
        QTest::newRow("older-server") << 404 << QString() << "Update the server to turn providers on or off here.";
        QTest::newRow("plain-http-refused") << 403 << "tls_required"
            << "Turning providers on or off needs an encrypted connection. Update the server to turn on HTTPS, or connect with SSH.";
        QTest::newRow("not-loaded") << 401 << QString() << "Provider settings couldn't be loaded from this server.";
    }
    void serverWithoutProviderSettingsShowsAHintInsteadOfSwitches() {
        QFETCH(int, status); QFETCH(QString, code); QFETCH(QString, hint);
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directoryStatus = status; server.refusal = {{"error", "refused"}, {"code", code}};
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        QVERIFY(controller.saveSettings({{"mode", "remote"}, {"url", server.url()}, {"notifications", false}}).isEmpty());
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QTRY_COMPARE(controller.providers().size(), 4);
        QVERIFY(board.openProviders());
        QTRY_VERIFY(board.shows("providersUpdateHint"));
        QCOMPARE(board.text("providersUpdateHint"), hint);
        // Rows still come from usage, with Hide but no switch.
        QCOMPARE(board.text("providerSettingStatus_Claude"), QStringLiteral("Connected"));
        QVERIFY(!board.shows("providerSettingEnabled_Claude"));
        QVERIFY(!board.shows("providersAppliesNow"));
        QVERIFY(!board.shows("providersSharedNote"));
        QVERIFY(board.shows("providerSettingHide_Claude"));
        board.capture(dir, QStringLiteral("settings-hint-%1").arg(QTest::currentDataTag()), "providersHeading");
    }

    void termsNoticeGatesTurningAProviderOn() {
        const QString notice = QStringLiteral("muse.ai's Terms forbid reverse engineering and bulk scraping. "
            "Its robots.txt prohibits automated collection without express written permission. There is no usage API; "
            "Headroom makes the request the site's Settings dialog makes, using your own browser sign-in for your own account. "
            "This can stop working when muse.ai changes. Read both pages before enabling.");
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.usage = accountRows();
        server.setEntry("muse", {{"terms", QJsonObject{{"id", "notice-one"}, {"text", notice}, {"links", QJsonArray{
            QJsonObject{{"label", "Muse Terms"}, {"url", "https://muse.example/terms"}},
            QJsonObject{{"label", "Muse robots.txt"}, {"url", "https://muse.example/robots.txt"}}}}}}});
        server.setEntry("grok", {{"locked_by", "environment"}});
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        connectRemote(controller, server);
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        QCOMPARE(board.text("providersSharedNote"), QStringLiteral("Changes apply to everyone using this server."));
        QVERIFY(board.shows("providersSharedNote"));
        auto toggle = board.item("providerSettingEnabled_Muse"); QVERIFY(toggle);
        QTRY_VERIFY(toggle->isVisible());
        QVERIFY(!toggle->property("checked").toBool());
        QVERIFY(!board.shows("providerTerms_Muse"));

        // Asking to turn it on shows the notice and sends nothing.
        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QVERIFY(!toggle->property("checked").toBool());
        QCOMPARE(board.text("providerTermsText_Muse"), notice);
        QCOMPARE(board.item("providerTermsText_Muse")->property("textFormat").toInt(), int(Qt::PlainText));
        auto confirm = board.item("providerTermsConfirm_Muse"); QVERIFY(confirm);
        QVERIFY(!confirm->isEnabled());
        board.capture(dir, "settings-terms", "providerSetting_Grok");
        UrlCapture urls;
        QDesktopServices::setUrlHandler("https", &urls, "capture");
        const bool opened = board.click("providerTermsLink_Muse_1");
        QDesktopServices::unsetUrlHandler("https");
        QVERIFY(opened);
        QCOMPARE(urls.urls, QList<QUrl>{QUrl("https://muse.example/robots.txt")});
        QVERIFY(board.click("providerTermsAccept_Muse"));
        QTRY_VERIFY(confirm->isEnabled());
        board.capture(dir, "settings-terms-accepted", "providerSetting_Grok");
        // Asking again while the notice is open starts the acknowledgement over.
        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(!board.item("providerTermsAccept_Muse")->property("checked").toBool());
        QVERIFY(!confirm->isEnabled());
        QVERIFY(board.shows("providerTerms_Muse"));
        // Leaving Settings drops the notice with its acknowledgement.
        QVERIFY(QMetaObject::invokeMethod(board.settings, "close"));
        QTRY_VERIFY(!board.settings->property("opened").toBool());
        QVERIFY(board.openProviders());
        QVERIFY(!board.shows("providerTerms_Muse"));
        // Every attempt needs its own acknowledgement.
        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QVERIFY(!board.item("providerTermsAccept_Muse")->property("checked").toBool());
        QVERIFY(!confirm->isEnabled());
        QVERIFY(board.click("providerTermsCancel_Muse"));
        QTRY_VERIFY(!board.shows("providerTerms_Muse"));
        QVERIFY(server.edits.isEmpty());
        // Closing the notice hands the keyboard back to the switch that opened it.
        QTRY_VERIFY(toggle->hasActiveFocus());

        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QVERIFY(!confirm->isEnabled());
        QVERIFY(board.click("providerTermsAccept_Muse"));
        QTRY_VERIFY(confirm->isEnabled());
        QVERIFY(board.click("providerTermsConfirm_Muse"));
        QTRY_COMPARE(server.edits.size(), 1);
        QCOMPARE(server.edits.first().id, QStringLiteral("muse"));
        QCOMPARE(server.edits.first().body, (QJsonObject{{"enabled", true}, {"terms_accepted", "notice-one"}}));
        QTRY_VERIFY(toggle->property("checked").toBool() && toggle->isEnabled());
        QVERIFY(!board.shows("providerTerms_Muse"));
        QTRY_VERIFY(toggle->hasActiveFocus());
        QTRY_COMPARE(board.text("providerSettingStatus_Muse"), QStringLiteral("Waiting for a reading"));
    }

    void providerWithoutANoticeTurnsOnAtOnce() {
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        connectRemote(controller, server);
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        // Antigravity is off until asked for, and the server lists it without a notice.
        auto toggle = board.item("providerSettingEnabled_Antigravity"); QVERIFY(toggle);
        QTRY_VERIFY(toggle->isVisible());
        QVERIFY(!toggle->property("checked").toBool());
        QVERIFY(board.click("providerSettingEnabled_Antigravity"));
        QTRY_COMPARE(server.edits.size(), 1);
        QCOMPARE(server.edits.first().id, QStringLiteral("antigravity"));
        QCOMPARE(server.edits.first().body, (QJsonObject{{"enabled", true}}));
        QVERIFY(!board.shows("providerTerms_Antigravity"));
        QTRY_VERIFY(toggle->property("checked").toBool() && toggle->isEnabled());
        QTRY_COMPARE(board.text("providerSettingStatus_Antigravity"), QStringLiteral("Waiting for a reading"));
    }

    void changedTermsReopenTheNoticeForANewAcknowledgement() {
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        connectRemote(controller, server);
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        QTRY_VERIFY(board.shows("providerSettingEnabled_Muse"));
        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QCOMPARE(board.text("providerTermsText_Muse"), QStringLiteral("Original notice"));
        // The server's notice changes while the old one is on screen.
        server.setEntry("muse", {{"terms", TestProviders::terms("notice-two")}});
        server.refusal = {{"error", "terms"}, {"code", "terms_required"}, {"terms", TestProviders::terms("notice-two")}};
        QVERIFY(board.click("providerTermsAccept_Muse"));
        QVERIFY(board.click("providerTermsConfirm_Muse"));
        QTRY_COMPARE(server.edits.size(), 1);
        QCOMPARE(server.edits.first().body, (QJsonObject{{"enabled", true}, {"terms_accepted", "notice-one"}}));
        QTRY_COMPARE(board.text("providerTermsText_Muse"), QStringLiteral("Updated notice"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QVERIFY(!board.item("providerTermsAccept_Muse")->property("checked").toBool());
        QVERIFY(!board.item("providerTermsConfirm_Muse")->isEnabled());
        auto toggle = board.item("providerSettingEnabled_Muse"); QVERIFY(toggle);
        QVERIFY(!toggle->property("checked").toBool());
        server.refusal = {};
        QTRY_VERIFY(toggle->isEnabled());
        QVERIFY(board.click("providerTermsAccept_Muse"));
        QTRY_VERIFY(board.item("providerTermsConfirm_Muse")->isEnabled());
        QVERIFY(board.click("providerTermsConfirm_Muse"));
        QTRY_COMPARE(server.edits.size(), 2);
        QCOMPARE(server.edits.last().body, (QJsonObject{{"enabled", true}, {"terms_accepted", "notice-two"}}));
        QTRY_VERIFY(toggle->property("checked").toBool() && toggle->isEnabled());
        QVERIFY(!board.shows("providerTerms_Muse"));
    }

    void refreshedTermsNeedANewAcknowledgementBeforeTurningOn() {
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        connectRemote(controller, server);
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        // Opening Settings asks for the directory again; the rows it already has stay usable meanwhile.
        server.holdDirectory = true;
        QVERIFY(board.openProviders());
        QTRY_VERIFY(server.directoryHeld());
        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QCOMPARE(board.text("providerTermsText_Muse"), QStringLiteral("Original notice"));
        QVERIFY(board.click("providerTermsAccept_Muse"));
        auto accept = board.item("providerTermsAccept_Muse"); QVERIFY(accept);
        auto confirm = board.item("providerTermsConfirm_Muse"); QVERIFY(confirm);
        QTRY_VERIFY(confirm->isEnabled());
        // The pending read then delivers a different notice.
        server.setEntry("muse", {{"terms", TestProviders::terms("notice-two")}});
        server.releaseDirectory();
        QTRY_COMPARE(board.text("providerTermsText_Muse"), QStringLiteral("Updated notice"));
        QVERIFY(board.shows("providerTerms_Muse"));
        QVERIFY(!accept->property("checked").toBool());
        QVERIFY(!confirm->isEnabled());
        QVERIFY(board.click("providerTermsConfirm_Muse"));
        // The first notice coming back doesn't bring its acknowledgement with it.
        server.setEntry("muse", {{"terms", TestProviders::terms("notice-one")}});
        controller.requestProviderDirectory();
        QTRY_COMPARE(board.text("providerTermsText_Muse"), QStringLiteral("Original notice"));
        QVERIFY(!accept->property("checked").toBool());
        QVERIFY(!confirm->isEnabled());
        server.setEntry("muse", {{"terms", TestProviders::terms("notice-two")}});
        controller.requestProviderDirectory();
        QTRY_COMPARE(board.text("providerTermsText_Muse"), QStringLiteral("Updated notice"));
        QVERIFY(server.edits.isEmpty());
        // Only the notice acknowledged on screen is sent.
        QVERIFY(board.click("providerTermsAccept_Muse"));
        QTRY_VERIFY(confirm->isEnabled());
        QVERIFY(board.click("providerTermsConfirm_Muse"));
        auto toggle = board.item("providerSettingEnabled_Muse"); QVERIFY(toggle);
        QTRY_VERIFY(toggle->property("checked").toBool() && toggle->isEnabled());
        QCOMPARE(server.edits.size(), 1);
        QCOMPARE(server.edits.first().body, (QJsonObject{{"enabled", true}, {"terms_accepted", "notice-two"}}));
    }

    void enablingElsewhereClosesTheTermsNoticeAndClearsConsent() {
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        connectRemote(controller, server);
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        server.holdDirectory = true;
        QVERIFY(board.openProviders());
        QTRY_VERIFY(server.directoryHeld());
        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QVERIFY(board.click("providerTermsAccept_Muse"));
        auto confirm = board.item("providerTermsConfirm_Muse"); QVERIFY(confirm);
        QTRY_VERIFY(confirm->isEnabled());

        server.setEntry("muse", {{"enabled", true}});
        server.releaseDirectory();
        auto toggle = board.item("providerSettingEnabled_Muse"); QVERIFY(toggle);
        QTRY_VERIFY(toggle->property("checked").toBool());
        QVERIFY(!board.shows("providerTerms_Muse"));
        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_COMPARE(server.edits.size(), 1);
        QCOMPARE(server.edits.first().body, (QJsonObject{{"enabled", false}}));
        QTRY_VERIFY(toggle->isEnabled() && !toggle->property("checked").toBool());
        QVERIFY(!board.shows("providerTerms_Muse"));

        QVERIFY(board.click("providerSettingEnabled_Muse"));
        QTRY_VERIFY(board.shows("providerTerms_Muse"));
        QVERIFY(!board.item("providerTermsAccept_Muse")->property("checked").toBool());
        QVERIFY(!confirm->isEnabled());
        QCOMPARE(server.edits.size(), 1);
    }

    void providerNotesExplainEachServerAnswer_data() {
        QTest::addColumn<bool>("startOn"); QTest::addColumn<QString>("lockedBy"); QTest::addColumn<QString>("code");
        QTest::addColumn<QString>("saved"); QTest::addColumn<QString>("note"); QTest::addColumn<bool>("retry");
        QTest::newRow("environment") << true << "environment" << QString() << "confirmed"
            << "Set by USAGE_PROVIDER_CLAUDE_ENABLED on the server." << false;
        QTest::newRow("config-unwritable") << true << QString() << "config_unwritable" << "confirmed"
            << "The server couldn't save its config file. Fix its permissions, then try again." << true;
        QTest::newRow("restart-required") << false << QString() << "restart_required" << "confirmed"
            << "The server's config changed since it started. Restart the server, then turn it on." << false;
        QTest::newRow("automatic-reset-armed") << true << QString() << "automatic_reset_armed" << "confirmed"
            << "Cancel the automatic reset on the Claude card first." << false;
        QTest::newRow("automatic-reset-unverified") << true << QString() << "automatic_reset_unverified" << "confirmed"
            << "The server couldn't check for an armed automatic reset. Try again." << false;
        QTest::newRow("config-busy") << true << QString() << "config_busy" << "confirmed"
            << "The server's config is being changed by something else. Try again." << true;
        QTest::newRow("saved-unconfirmed") << true << QString() << QString() << "unconfirmed"
            << "Saved. The server couldn't confirm the change is safely on disk." << false;
    }
    void providerNotesExplainEachServerAnswer() {
        QFETCH(bool, startOn); QFETCH(QString, lockedBy); QFETCH(QString, code); QFETCH(QString, saved);
        QFETCH(QString, note); QFETCH(bool, retry);
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.setEntry("claude", {{"enabled", startOn}, {"locked_by", lockedBy.isEmpty() ? QJsonValue() : QJsonValue(lockedBy)}});
        if (!code.isEmpty()) server.refusal = {{"error", "refused"}, {"code", code}};
        server.saved = saved;
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        connectRemote(controller, server);
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        auto toggle = board.item("providerSettingEnabled_Claude"); QVERIFY(toggle);
        QTRY_VERIFY(toggle->isVisible());
        QCOMPARE(toggle->property("checked").toBool(), startOn);
        if (lockedBy == QStringLiteral("environment")) {
            QVERIFY(!toggle->isEnabled());
            QVERIFY(board.shows("providerSettingNote_Claude"));
            QCOMPARE(board.text("providerSettingNote_Claude"), note);
            QVERIFY(board.click("providerSettingEnabled_Claude"));
            board.capture(dir, QStringLiteral("settings-note-%1").arg(QTest::currentDataTag()), "providersHeading");
            QVERIFY(server.edits.isEmpty());
            return;
        }
        QVERIFY(!board.shows("providerSettingNote_Claude"));
        QVERIFY(board.click("providerSettingEnabled_Claude"));
        QTRY_COMPARE(server.edits.size(), 1);
        QCOMPARE(server.edits.first().body, (QJsonObject{{"enabled", !startOn}}));
        QTRY_COMPARE(board.text("providerSettingNote_Claude"), note);
        QVERIFY(board.shows("providerSettingNote_Claude"));
        // Only a saved change moves the box; a refusal leaves it on the server's state, ready to retry.
        QTRY_VERIFY(toggle->isEnabled());
        QCOMPARE(toggle->property("checked").toBool(), code.isEmpty() ? !startOn : startOn);
        board.capture(dir, QStringLiteral("settings-note-%1").arg(QTest::currentDataTag()), "providersHeading");
        if (!retry) return;
        server.refusal = {};
        QVERIFY(board.click("providerSettingEnabled_Claude"));
        QTRY_COMPARE(server.edits.size(), 2);
        QTRY_VERIFY(toggle->isEnabled() && toggle->property("checked").toBool() != startOn);
        QVERIFY(!board.shows("providerSettingNote_Claude"));
        QCOMPARE(board.text("providerSettingStatus_Claude"), QStringLiteral("Off"));
    }

    void pendingChangeShowsTheRequestAndAFailureRestoresTheSwitch() {
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.hold = true;
        server.refusal = {{"error", "refused"}, {"code", "config_busy"}};
        QTemporaryDir dir; QVERIFY(dir.isValid());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(), {}, false);
        connectRemote(controller, server);
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        auto toggle = board.item("providerSettingEnabled_Claude"); QVERIFY(toggle);
        QTRY_VERIFY(toggle->isVisible() && toggle->property("checked").toBool());
        toggle->forceActiveFocus(Qt::TabFocusReason);
        QTRY_VERIFY(toggle->hasActiveFocus());
        QTest::keyClick(board.window, Qt::Key_Space);
        QTRY_COMPARE(server.edits.size(), 1);
        // While the server hasn't answered, the row shows what was asked and no switch takes another change.
        QVERIFY(!toggle->property("checked").toBool());
        QCOMPARE(board.text("providerSettingStatus_Claude"), QStringLiteral("Turning off…"));
        QVERIFY(!toggle->isEnabled());
        QVERIFY(!board.item("providerSettingEnabled_Cursor")->isEnabled());
        QTest::keyClick(board.window, Qt::Key_Space);
        board.capture(dir, "settings-pending", "providersHeading");
        server.release();
        QTRY_VERIFY(toggle->isEnabled());
        QVERIFY(toggle->property("checked").toBool());
        QCOMPARE(board.text("providerSettingStatus_Claude"), QStringLiteral("Connected"));
        QCOMPARE(board.text("providerSettingNote_Claude"),
                 QStringLiteral("The server's config is being changed by something else. Try again."));
        // The same row is still there, so the keyboard stays on the switch.
        QTRY_VERIFY(toggle->hasActiveFocus());
        QCOMPARE(server.edits.size(), 1);
    }

    void connectActionsFollowWhereSigningInHelps_data() {
        QTest::addColumn<QString>("mode"); QTest::addColumn<QString>("provider"); QTest::addColumn<QString>("command");
        QTest::addColumn<QString>("url"); QTest::addColumn<QString>("openLabel"); QTest::addColumn<QStringList>("lines");
        QTest::newRow("local-cursor") << "local" << "Cursor" << "cursor-agent login" << "https://cursor.com/login"
            << "Open cursor.com" << QStringList{};
        QTest::newRow("remote-cursor-without-sharing") << "remote" << "Cursor" << "cursor-agent login" << "https://cursor.com/login"
            << QString() << QStringList{"Run cursor-agent login on the server.", "Or sign in to cursor.com in Firefox on the server."};
        QTest::newRow("local-muse-without-command") << "local" << "Muse" << QString() << "https://muse.ai"
            << "Open muse.ai" << QStringList{};
        QTest::newRow("remote-muse-without-command") << "remote" << "Muse" << QString() << "https://muse.ai"
            << QString() << QStringList{"Or sign in to muse.ai in Firefox on the server."};
    }
    void connectActionsFollowWhereSigningInHelps() {
        QFETCH(QString, mode); QFETCH(QString, provider); QFETCH(QString, command); QFETCH(QString, url);
        QFETCH(QString, openLabel); QFETCH(QStringList, lines);
        const bool opensSite = !openLabel.isEmpty();
        const QByteArray payload = QJsonDocument(QJsonArray{QJsonObject{{"provider_name", provider}, {"account_presence", "absent"},
            {"error", QStringLiteral("Not signed in to %1.").arg(provider)}, {"is_success", false}, {"needs_reauth", true},
            {"buckets", QJsonArray{}},
            {"auth", QJsonObject{{"state", "signed_out"}, {"sign_in_command", command.isEmpty() ? QJsonValue() : QJsonValue(command)},
                {"sign_in_url", url}, {"checked", QJsonArray{QJsonObject{{"kind", "browser"}, {"name", "Firefox"},
                    {"status", "signed_out"}}}}}}}}).toJson();
        QTemporaryDir dir; QVERIFY(dir.isValid());
        SettingsService saved(dir.filePath("settings.json"), false);
        auto settings = saved.value();
        settings.connectionMode = mode; settings.shareBrowserSignIns = true;
        if (mode == QStringLiteral("remote")) settings.url = "https://fixture.invalid";
        QVERIFY(saved.save(settings).isEmpty());
        ControllerFixture controller(saved.path(), payload);
        controller.refresh();
        QVERIFY(controller.injectProviderDirectory(directoryWithOff({})));
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        // Settings says where to sign in whenever it has no Open link; the dashboard's
        // no-account list does so only for a row with no command either.
        for (const QString list : {"emptyProvider", "providerSetting"}) {
            const bool saysWhere = !opensSite && (list == QStringLiteral("providerSetting") || command.isEmpty());
            if (list == QStringLiteral("providerSetting")) {
                QVERIFY(board.openProviders());
                QCOMPARE(board.text("providerSettingStatus_" + provider), QStringLiteral("Not found"));
            } else {
                QTRY_VERIFY(board.shows("emptyProvider_" + provider));
                board.capture(dir, QStringLiteral("empty-connect-%1").arg(QTest::currentDataTag()));
            }
            QCOMPARE(board.shows(list + "Command_" + provider), !command.isEmpty());
            if (!command.isEmpty()) QCOMPARE(board.text(list + "Command_" + provider), command);
            QCOMPARE(board.shows(list + "Open_" + provider), opensSite);
            if (opensSite) QCOMPARE(board.text(list + "Open_" + provider), openLabel);
            QCOMPARE(board.shows(list + "Connect_" + provider), saysWhere);
            if (!saysWhere) continue;
            const QStringList shown = board.text(list + "Connect_" + provider).split('\n');
            for (const auto &line : lines) QVERIFY2(shown.contains(line), qPrintable(list + ": " + shown.join(" | ")));
        }
        QCOMPARE(board.shows("providersSharedNote"), mode != QStringLiteral("local"));
        if (!command.isEmpty()) {
            QGuiApplication::clipboard()->clear();
            QVERIFY(board.click("providerSettingCopy_" + provider));
            QCOMPARE(QGuiApplication::clipboard()->text(), command);
        }
        if (opensSite) {
            UrlCapture urls;
            QDesktopServices::setUrlHandler("https", &urls, "capture");
            const bool clicked = board.click("providerSettingOpen_" + provider);
            QDesktopServices::unsetUrlHandler("https");
            QVERIFY(clicked);
            QCOMPARE(urls.urls, QList<QUrl>{QUrl(url)});
        }
        board.capture(dir, QStringLiteral("settings-connect-%1").arg(QTest::currentDataTag()), "providersHeading");
    }

    void agyInstallRunsFromSettingsInLocalMode_data() {
        QTest::addColumn<QString>("script"); QTest::addColumn<QString>("status"); QTest::addColumn<int>("refreshes");
        QTest::newRow("installed") << "installed" << "Installed agy 1.5.26. The first reading can take a minute or two." << 1;
        QTest::newRow("unconfirmed") << "no-terminal" << "The installer stopped before reporting a result, so the outcome is unknown. "
            "Headroom is checking whether agy is installed." << 0;
    }
    void agyInstallRunsFromSettingsInLocalMode() {
        QFETCH(QString, script); QFETCH(QString, status); QFETCH(int, refreshes);
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QVERIFY(QDir().mkpath(dir.filePath("bin")));
        QVERIFY(QFile::copy(QStringLiteral(TOOL_INSTALL_FIXTURE_PATH), dir.filePath(helperName())));
        const QString record = dir.filePath("record.jsonl");
        qputenv("HEADROOM_TOOL_FIXTURE_RECORD", record.toUtf8());
        ToolInstallOptions options;
        options.applicationPath = dir.filePath("bin/headroom");
        options.gate = [] { return true; };
        ToolInstallService installer(options);
        const QString installDir = QDir(dir.path()).filePath("tools/" + script);
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = agyDirectory(hostPlatform(), installDir);
        ManagedServerOptions local; local.localUrl = QUrl(server.url());
        local.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, local, TestUsage::disabledCredentials(), {}, false);
        controller.setToolInstaller(&installer);
        QVERIFY(controller.saveSettings({{"mode", "local"}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        QTRY_VERIFY(board.shows("providerCliAction_Antigravity"));
        QCOMPARE(board.text("providerCliAction_Antigravity"), QStringLiteral("Install agy…"));
        QCOMPARE(board.text("providerCliNote_Antigravity"), QStringLiteral("agy isn't installed on this computer."));
        QVERIFY(!board.shows("providerCliCommand_Antigravity"));
        QVERIFY(!board.shows("providerCliConsent_Antigravity"));
        QVERIFY(board.click("providerCliAction_Antigravity"));
        QTRY_VERIFY(board.shows("providerCliConsent_Antigravity"));
        QVERIFY(!board.shows("providerCliAction_Antigravity"));
        QVERIFY(board.text("providerCliConsentText_Antigravity").contains(installDir));
        QCOMPARE(board.text("providerCliConfirm_Antigravity"), QStringLiteral("Download and install"));
        board.capture(dir, QStringLiteral("settings-agy-consent-%1").arg(QTest::currentDataTag()), "providersHeading");
        QVERIFY(!QFile::exists(record));
        // Settings is open, so the directory read it asked for is already counted.
        QTRY_VERIFY(!controller.state()["loading"].toBool());
        const int reads = server.directoryReads;
        QSignalSpy finished(&installer, &ToolInstallService::finished);
        QVERIFY(board.click("providerCliConfirm_Antigravity"));
        QVERIFY(finished.wait(10000));
        QTRY_VERIFY(board.shows("providerCliStatus_Antigravity"));
        QCOMPARE(board.text("providerCliStatus_Antigravity"), status);
        QVERIFY(QFile::exists(record));
        QTRY_COMPARE(server.directoryReads, reads + 1);
        QTRY_COMPARE(server.refreshes, refreshes);
        QTest::qWait(100);
        QCOMPARE(server.directoryReads, reads + 1);
        QCOMPARE(server.refreshes, refreshes);
        const bool unknown = refreshes == 0;
        QCOMPARE(board.shows("providerCliDone_Antigravity"), !unknown);
        QCOMPARE(board.shows("providerCliRetry_Antigravity"), unknown);
        QCOMPARE(board.shows("providerCliDismiss_Antigravity"), unknown);
        QVERIFY(!board.shows("providerCliStop_Antigravity"));
        QVERIFY(!board.shows("providerCliAction_Antigravity"));
        board.capture(dir, QStringLiteral("settings-agy-%1").arg(QTest::currentDataTag()), "providersHeading");
        QVERIFY(board.click(unknown ? "providerCliDismiss_Antigravity" : "providerCliDone_Antigravity"));
        QTRY_VERIFY(!board.shows("providerCliStatus_Antigravity"));
        QTRY_VERIFY(board.shows("providerCliAction_Antigravity"));
        qunsetenv("HEADROOM_TOOL_FIXTURE_RECORD");
    }

    void agyGuidanceOverSshHasACommandAndNoInstall() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QVERIFY(QDir().mkpath(dir.filePath("bin")));
        QVERIFY(QFile::copy(QStringLiteral(TOOL_INSTALL_FIXTURE_PATH), dir.filePath(helperName())));
        ToolInstallOptions options;
        options.applicationPath = dir.filePath("bin/headroom");
        options.gate = [] { return true; };
        ToolInstallService installer(options);
        const auto directoryFile = dir.filePath("directory.json");
        QFile file(directoryFile); QVERIFY(file.open(QIODevice::WriteOnly));
        file.write(TestProviders::json(agyDirectory(hostPlatform(), QDir(dir.path()).filePath("tools/installed")))); file.close();
        qputenv("HEADROOM_UI_SSH_DIRECTORY", directoryFile.toUtf8());
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, TestUsage::disabledCredentials(),
            SshOptions{QCoreApplication::applicationFilePath(), 2000}, false);
        controller.setToolInstaller(&installer);
        QVERIFY(controller.saveSettings({{"mode", "ssh"}, {"sshUrl", "ssh://agy-guide"}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        QTRY_VERIFY(board.shows("providerCliNote_Antigravity"));
        QCOMPARE(board.text("providerCliNote_Antigravity"),
            QStringLiteral("agy isn't installed on the server. To install Headroom's copy, run this there:"));
        QVERIFY(board.shows("providerCliCommand_Antigravity"));
        QCOMPARE(board.text("providerCliCommand_Antigravity"), QStringLiteral("headroom providers install antigravity"));
        QVERIFY(!board.shows("providerCliAction_Antigravity"));
        QVERIFY(!board.shows("providerCliConsent_Antigravity"));
        QGuiApplication::clipboard()->clear();
        QVERIFY(board.click("providerCliCopy_Antigravity"));
        QCOMPARE(QGuiApplication::clipboard()->text(), QStringLiteral("headroom providers install antigravity"));
        board.capture(dir, "settings-agy-ssh", "providersHeading");
        qunsetenv("HEADROOM_UI_SSH_DIRECTORY");
    }

    void pollUpdatesCardsAndMetersInPlaceWithoutRebuilding() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        ControllerFixture controller(dir.filePath("settings.json"), TestUsage::richSnapshot("ok"));
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QTRY_COMPARE(controller.providers().size(), 2);
        QPointer<QQuickItem> cursorCard = findItem(board.window->contentItem(), "providerCard_Cursor");
        QPointer<QQuickItem> grokCard = findItem(board.window->contentItem(), "providerCard_Grok");
        QPointer<QQuickItem> weeklyMeter = findItem(board.window->contentItem(), "meter_Cursor_weekly");
        QPointer<QQuickItem> details = findItem(board.window->contentItem(), "usageDetails_Cursor");
        QVERIFY(cursorCard); QVERIFY(grokCard); QVERIFY(weeklyMeter); QVERIFY(details);
        QVERIFY(details->setProperty("expanded", true));
        QTRY_VERIFY(details->property("expanded").toBool());

        QSignalSpy providersSpy(&controller, &Controller::providersChanged);
        QSignalSpy directorySpy(&controller, &Controller::providerDirectoryChanged);
        controller.providerCliGateChanged();
        QCOMPARE(providersSpy.size(), 0);
        QCOMPARE(directorySpy.size(), 1);
        QCOMPARE(findItem(board.window->contentItem(), "providerCard_Cursor"), cursorCard.data());
        QCOMPARE(findItem(board.window->contentItem(), "meter_Cursor_weekly"), weeklyMeter.data());
        QVERIFY(details->property("expanded").toBool());

        auto updated = QJsonDocument::fromJson(TestUsage::richSnapshot("ok")).array();
        auto cursor = updated[0].toObject();
        auto buckets = cursor["buckets"].toArray();
        auto weekly = buckets[0].toObject();
        weekly["utilization"] = 71;
        buckets[0] = weekly;
        cursor["buckets"] = buckets;
        updated[0] = cursor;
        controller.replaceSnapshot(QJsonDocument(updated).toJson());
        auto percent = findItem(board.window->contentItem(), "meterPercent_Cursor_weekly"); QVERIFY(percent);
        QTRY_COMPARE(percent->property("text").toString(), QStringLiteral("71%"));
        QVERIFY(cursorCard); QVERIFY(weeklyMeter); QVERIFY(details);
        QCOMPARE(findItem(board.window->contentItem(), "providerCard_Cursor"), cursorCard.data());
        QCOMPARE(findItem(board.window->contentItem(), "meter_Cursor_weekly"), weeklyMeter.data());
        QCOMPARE(findItem(board.window->contentItem(), "usageDetails_Cursor"), details.data());
        QVERIFY(details->property("expanded").toBool());

        controller.moveProvider("Grok", "Cursor", false);
        QTRY_VERIFY(grokCard->y() < cursorCard->y());
        QVERIFY(findItem(board.window->contentItem(), "usageDetails_Cursor")->property("expanded").toBool());
        QVERIFY(!findItem(board.window->contentItem(), "usageDetails_Grok")->property("expanded").toBool());
    }

    void agyConsentClosesWithSettingsAndRetryHidesWhenUnoffered() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        QVERIFY(QDir().mkpath(dir.filePath("bin")));
        QVERIFY(QFile::copy(QStringLiteral(TOOL_INSTALL_FIXTURE_PATH), dir.filePath(helperName())));
        const QString record = dir.filePath("record.jsonl");
        qputenv("HEADROOM_TOOL_FIXTURE_RECORD", record.toUtf8());
        auto unsetRecord = qScopeGuard([] { qunsetenv("HEADROOM_TOOL_FIXTURE_RECORD"); });
        ToolInstallOptions options;
        options.applicationPath = dir.filePath("bin/headroom");
        options.gate = [] { return true; };
        ToolInstallService installer(options);
        const QString installDir = QDir(dir.path()).filePath("tools/no-terminal");
        ProviderBackend server; QVERIFY(server.listen(QHostAddress::LocalHost));
        server.directory = agyDirectory(hostPlatform(), installDir);
        ManagedServerOptions local; local.localUrl = QUrl(server.url());
        local.executablePath = dir.filePath("must-not-spawn");
        Controller controller(dir.filePath("settings.json"), nullptr, false, local, TestUsage::disabledCredentials(), {}, false);
        controller.setToolInstaller(&installer);
        QVERIFY(controller.saveSettings({{"mode", "local"}, {"notifications", false}}).isEmpty());
        QTRY_COMPARE(controller.providersCapability(), QStringLiteral("supported"));
        Board board(controller, dir); QVERIFY(board.window);
        QVERIFY(QTest::qWaitForWindowExposed(board.window));
        QVERIFY(board.openProviders());
        QTRY_VERIFY(board.shows("providerCliAction_Antigravity"));

        QVERIFY(board.click("providerCliAction_Antigravity"));
        QTRY_VERIFY(board.shows("providerCliConsent_Antigravity"));
        QCOMPARE(controller.providerCliInstall()["consent_id"].toString(), QStringLiteral("antigravity"));
        auto settingsPanel = board.window->findChild<QObject *>("settingsPanel"); QVERIFY(settingsPanel);
        QVERIFY(QMetaObject::invokeMethod(settingsPanel, "close"));
        QTRY_VERIFY(!settingsPanel->property("opened").toBool());
        QVERIFY(controller.providerCliInstall()["consent_id"].toString().isEmpty());

        QVERIFY(board.openProviders());
        QTRY_VERIFY(board.shows("providerCliAction_Antigravity"));
        QVERIFY(!board.shows("providerCliConsent_Antigravity"));
        QVERIFY(board.click("providerCliAction_Antigravity"));
        QTRY_VERIFY(board.shows("providerCliConsent_Antigravity"));
        QSignalSpy finished(&installer, &ToolInstallService::finished);
        QVERIFY(board.click("providerCliConfirm_Antigravity"));
        QVERIFY(finished.wait(10000));
        QTRY_VERIFY(board.shows("providerCliRetry_Antigravity"));
        QVERIFY(board.shows("providerCliDismiss_Antigravity"));
        server.directory = patchedDirectory(TestProviders::directory(), "antigravity", {{"enabled", true}, {"cli", QJsonObject{
            {"command", "agy"}, {"state", "present"}, {"version", "1.5.26"}, {"installable", true},
            {"platform", hostPlatform()}, {"install_dir", installDir}, {"install_command", "headroom providers install antigravity"}}}});
        controller.requestProviderDirectory();
        QTRY_VERIFY(!board.shows("providerCliRetry_Antigravity"));
        QVERIFY(board.shows("providerCliDismiss_Antigravity"));
    }

    void focusRingsMuseCodeIconNextResetAndLazyDiagnostics() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        const auto now = QDateTime::currentDateTimeUtc();
        // Format a later reset (+3h) with a negative offset and an earlier reset (+1h) with Z so
        // lexicographical sorting would disagree with numeric Date.parse().
        const QString laterReset = now.addSecs(3 * 3600).toOffsetFromUtc(-5 * 3600).toString(Qt::ISODate);
        const QString earlierReset = now.addSecs(3600).toString(Qt::ISODate);
        QJsonArray rows;
        rows.append(QJsonObject{{"provider_name", "MuseCode"}, {"subtitle", "Personal"}, {"is_success", true},
            {"error", QJsonValue::Null}, {"needs_reauth", false},
            {"buckets", QJsonArray{QJsonObject{{"id", "session"}, {"label", "5-Hour"}, {"utilization", 25},
                {"resets_at", laterReset}, {"status_text", QJsonValue::Null}}}}});
        rows.append(QJsonObject{{"provider_name", "Claude"}, {"subtitle", "Pro"}, {"is_success", true},
            {"error", QJsonValue::Null}, {"needs_reauth", false},
            {"buckets", QJsonArray{QJsonObject{{"id", "session"}, {"label", "5-Hour"}, {"utilization", 40},
                {"resets_at", earlierReset}, {"status_text", QJsonValue::Null}}}}});
        ControllerFixture controller(dir.filePath("settings.json"), QJsonDocument(rows).toJson());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, true);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 720); window->show(); window->requestActivate();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 2);

        auto iconFrame = findItem(window->contentItem(), "providerIconFrame_MuseCode"); QVERIFY(iconFrame);
        auto icon = findItem(window->contentItem(), "providerIcon_MuseCode"); QVERIFY(icon);
        QVERIFY(!iconFrame->isVisible());
        QVERIFY(icon->property("source").toUrl().isEmpty());

        const QString nextReset = window->property("nextReset").toString();
        QVERIFY2(nextReset.startsWith("1h") || nextReset.startsWith("59m") || nextReset.startsWith("58m"),
            qPrintable(nextReset));

        auto header = findItem(window->contentItem(), "providerHeader_Claude"); QVERIFY(header);
        auto focusRing = findItem(window->contentItem(), "providerHeaderFocus_Claude"); QVERIFY(focusRing);
        QVERIFY(!focusRing->isVisible());
        header->forceActiveFocus(Qt::TabFocusReason);
        QTRY_VERIFY(focusRing->isVisible());
        auto *headerIface = QAccessible::queryAccessibleInterface(header); QVERIFY(headerIface);
        QCOMPARE(headerIface->text(QAccessible::Name), QStringLiteral("Claude"));

        auto settingsPanel = window->findChild<QObject *>("settingsPanel"); QVERIFY(settingsPanel);
        QVERIFY(QMetaObject::invokeMethod(settingsPanel, "open"));
        QTRY_VERIFY(settingsPanel->property("opened").toBool());
        auto saveBtn = findItem(window->contentItem(), "saveConnection"); QVERIFY(saveBtn);
        saveBtn->forceActiveFocus(Qt::TabFocusReason);
        QTRY_VERIFY(saveBtn->property("visualFocus").toBool());
        auto saveBg = saveBtn->property("background").value<QQuickItem *>(); QVERIFY(saveBg);
        const QColor saveFill = saveBg->property("color").value<QColor>();
        const QColor saveBorder = saveBg->property("border").value<QObject *>()->property("color").value<QColor>();
        QVERIFY2(saveBorder != saveFill, "accent button focus border must contrast with fill");
        auto unusedCheck = findItem(window->contentItem(), "unusedReminders"); QVERIFY(unusedCheck);
        QVERIFY(unusedCheck->setProperty("checked", true));
        unusedCheck->forceActiveFocus(Qt::TabFocusReason);
        QTRY_VERIFY(unusedCheck->property("activeFocus").toBool());
        auto checkIndicator = unusedCheck->property("indicator").value<QQuickItem *>(); QVERIFY(checkIndicator);
        QVERIFY2(checkIndicator->property("border").value<QObject *>()->property("color").value<QColor>()
                 != checkIndicator->property("color").value<QColor>(),
                 "checked CheckBox focus border must contrast with purple fill");
        QVERIFY(QMetaObject::invokeMethod(settingsPanel, "close"));
        QTRY_VERIFY(!settingsPanel->property("opened").toBool());

        auto diagnostics = window->findChild<QObject *>("diagnosticsPanel"); QVERIFY(diagnostics);
        auto diagContent = diagnostics->property("contentItem").value<QQuickItem *>(); QVERIFY(diagContent);
        auto log = findItem(diagContent, "diagnosticLog"); QVERIFY(log);
        controller.logUpdate(QStringLiteral("logged-while-closed"));
        QCOMPARE(log->property("text").toString(), QString());
        QVERIFY(QMetaObject::invokeMethod(diagnostics, "open"));
        QTRY_VERIFY(diagnostics->property("opened").toBool());
        QTRY_VERIFY(log->property("text").toString().contains("logged-while-closed"));
        controller.logUpdate(QStringLiteral("logged-while-open"));
        QTRY_VERIFY(log->property("text").toString().contains("logged-while-open"));
        controller.clearDiagnostics();
        QTRY_COMPARE(log->property("text").toString(), QString());
        QVERIFY(QMetaObject::invokeMethod(diagnostics, "close"));
        QTRY_VERIFY(!diagnostics->property("opened").toBool());
        QCOMPARE(log->property("text").toString(), QString());
    }

    void offlineBannerAndCountdownReflectRetainedReadings() {
        QTemporaryDir dir; QVERIFY(dir.isValid());
        ScriptedBackend backend; QVERIFY(backend.listen());
        enum class Mode { Ok, HttpError, Drop } mode = Mode::Ok;
        backend.respond = [&](const QByteArray &) {
            if (mode == Mode::Ok) return httpResponse(200, TestUsage::snapshot());
            if (mode == Mode::HttpError) return httpResponse(503, R"({"error":"unavailable"})");
            return QByteArray();
        };
        CredentialServiceOptions credentials; credentials.enabled = false;
        Controller controller(dir.filePath("settings.json"), nullptr, false, {}, credentials);
        QVERIFY(controller.saveSettings(QVariantMap{{"mode", "remote"}, {"url", backend.url()}, {"interval", 60}, {"notifications", false}}).isEmpty());
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo appInfo; UpdateService updateService(false); RemoteUpdateService remoteUpdate;
        QQmlApplicationEngine engine;
        loadDashboard(engine, controller, startup, appInfo, updateService, remoteUpdate, false);
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(900, 760); window->show();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        QTRY_COMPARE(controller.providers().size(), 4);

        mode = Mode::HttpError;
        controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("offline"));
        auto banner = findItem(window->contentItem(), "offlineBanner"); QVERIFY(banner);
        QTRY_VERIFY(banner->isVisible());
        QVERIFY2(!banner->property("text").toString().contains("Last readings are retained."),
            qPrintable(banner->property("text").toString()));

        QSignalSpy changedSpy(&controller, &Controller::changed);
        QSignalSpy retrySpy(&controller, &Controller::retrySecondsChanged);
        const int initialRetry = controller.retrySeconds();
        QVERIFY(initialRetry > 1);
        QTRY_VERIFY_WITH_TIMEOUT(retrySpy.size() >= 1 && controller.retrySeconds() < initialRetry, 3000);
        QCOMPARE(changedSpy.size(), 0);
        auto diagnostics = window->findChild<QObject *>("diagnosticsPanel"); QVERIFY(diagnostics);
        QVERIFY(QMetaObject::invokeMethod(diagnostics, "open"));
        QTRY_VERIFY(diagnostics->property("opened").toBool());
        auto diagStatus = findItem(window->contentItem(), "diagnosticsStatus"); QVERIFY(diagStatus);
        QVERIFY(diagStatus->property("text").toString().contains("Next retry in "));
        QVERIFY(QMetaObject::invokeMethod(diagnostics, "close"));

        mode = Mode::Ok;
        controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("ready"));
        mode = Mode::Drop;
        controller.refresh();
        QTRY_COMPARE(controller.state()["status"].toString(), QStringLiteral("offline"));
        QTRY_VERIFY2(banner->property("text").toString().contains("Last readings are retained."),
            qPrintable(banner->property("text").toString()));
    }

    void creditsBadgeAndDeltaAnimations_data() {
        QTest::addColumn<QSize>("size");
        QTest::newRow("compact") << QSize(539, 940);
        QTest::newRow("wide") << QSize(960, 820);
    }

    void creditsBadgeAndDeltaAnimations() {
        QFETCH(QSize, size);
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        const QString reset = QDateTime::currentDateTimeUtc().addSecs(3 * 3600).toString(Qt::ISODate);
        const auto buildSnapshot = [&](double codexCredits, qint64 claudeCents, double agyCredits, qint64 grokCents) {
            QJsonObject claude{
                {"provider_name", "Claude"}, {"provider_type", "Claude"}, {"subtitle", "Ultra"}, {"is_success", true},
                {"error", QJsonValue::Null}, {"needs_reauth", false},
                {"buckets", QJsonArray{
                    QJsonObject{{"id", "session"}, {"label", "Current Session"}, {"utilization", 22.0}, {"resets_at", reset}, {"measurement", "percent"}},
                    QJsonObject{{"id", "weekly"}, {"label", "Weekly"}, {"utilization", 38.0}, {"resets_at", reset}, {"measurement", "percent"}},
                }},
                {"rate_limit_reset_credits", QJsonObject{{"available_count", 2}}},
                {"usage_details", QJsonObject{{"finances", QJsonObject{
                    {"state", "ok"}, {"observed_at", QDateTime::currentDateTimeUtc().toString(Qt::ISODateWithMs)},
                    {"items", QJsonArray{QJsonObject{{"currency", "USD"}, {"prepaid_remaining_minor", claudeCents}, {"auto_top_up_enabled", true}}}}
                }}}}
            };
            QJsonObject codex{
                {"provider_name", "Codex"}, {"provider_type", "Codex"}, {"subtitle", "Pro"}, {"is_success", true},
                {"error", QJsonValue::Null}, {"needs_reauth", false},
                {"buckets", QJsonArray{
                    QJsonObject{{"id", "credits"}, {"label", "Credits"}, {"utilization", 0.0}, {"measurement", "status"}, {"status_text", QString("%1 credits left").arg(codexCredits)}},
                    QJsonObject{{"id", "session"}, {"label", "5-Hour"}, {"utilization", 14.0}, {"resets_at", reset}, {"measurement", "percent"}},
                    QJsonObject{{"id", "weekly"}, {"label", "Weekly"}, {"utilization", 41.0}, {"resets_at", reset}, {"measurement", "percent"}},
                }},
                {"usage_details", QJsonObject{{"credits", QJsonObject{
                    {"state", "ok"}, {"observed_at", QDateTime::currentDateTimeUtc().toString(Qt::ISODateWithMs)},
                    {"unit", "credits"}, {"label", "Credits"}, {"remaining", codexCredits},
                    {"unlimited", false}, {"limit_reached", false},
                    {"detail_text", "~120–240 local msgs · ~30–60 cloud msgs"}
                }}}}
            };
            QJsonObject agy{
                {"provider_name", "Antigravity"}, {"provider_type", "Antigravity"}, {"is_success", true},
                {"error", QJsonValue::Null}, {"needs_reauth", false},
                {"buckets", QJsonArray{
                    QJsonObject{{"id", "session"}, {"label", "Gemini 5-Hour"}, {"utilization", 18.0}, {"resets_at", reset}, {"measurement", "percent"}},
                    QJsonObject{{"id", "weekly"}, {"label", "Gemini Weekly"}, {"utilization", 35.0}, {"resets_at", reset}, {"measurement", "percent"}},
                }},
                {"usage_details", QJsonObject{{"credits", QJsonObject{
                    {"state", "ok"}, {"observed_at", QDateTime::currentDateTimeUtc().toString(Qt::ISODateWithMs)},
                    {"unit", "ai_credits"}, {"label", "AI Credits"}, {"remaining", agyCredits}, {"unlimited", false}
                }}}}
            };
            QJsonObject grok{
                {"provider_name", "Grok"}, {"provider_type", "Grok"}, {"subtitle", "SuperGrok"}, {"is_success", true},
                {"error", QJsonValue::Null}, {"needs_reauth", false},
                {"buckets", QJsonArray{
                    QJsonObject{{"id", "weekly"}, {"label", "Weekly"}, {"utilization", 26.0}, {"resets_at", reset}, {"measurement", "percent"}},
                }},
                {"usage_details", QJsonObject{{"finances", QJsonObject{
                    {"state", "ok"}, {"observed_at", QDateTime::currentDateTimeUtc().toString(Qt::ISODateWithMs)},
                    {"items", QJsonArray{QJsonObject{{"currency", "USD"}, {"prepaid_remaining_minor", grokCents}}}}
                }}}}
            };
            return QJsonDocument(QJsonArray{claude, codex, agy, grok}).toJson();
        };

        ControllerFixture controller(dir.filePath("settings.json"), buildSnapshot(56222.03, 2500, 2500.0, 2002));
        StartupService startup(dir.path(), QCoreApplication::applicationFilePath(), false);
        AppInfo info; UpdateService updates(false); RemoteUpdateService remote;
        QQmlApplicationEngine engine;
        engine.rootContext()->setContextProperty("backend", &controller);
        engine.rootContext()->setContextProperty("startupService", &startup);
        engine.rootContext()->setContextProperty("appInfo", &info);
        engine.rootContext()->setContextProperty("updateService", &updates);
        engine.rootContext()->setContextProperty("remoteUpdateService", &remote);
        engine.rootContext()->setContextProperty("trayAvailable", true);
        engine.rootContext()->setContextProperty("startHidden", true);
        engine.rootContext()->setContextProperty("captureMode", false);
        engine.load(QUrl::fromLocalFile(QString(SOURCE_DIR) + "/qml/Main.qml"));
        QVERIFY(!engine.rootObjects().isEmpty());
        auto window = qobject_cast<QQuickWindow *>(engine.rootObjects().first()); QVERIFY(window);
        window->resize(size);
        window->show(); window->requestActivate();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_COMPARE(controller.providers().size(), 4);

        auto badge = [&](const QString &p) { return findItem(window->contentItem(), "creditBadge_" + p); };
        auto value = [&](const QString &p) { return findItem(window->contentItem(), "creditValue_" + p); };
        auto delta = [&](const QString &p) { return findItem(window->contentItem(), "creditDelta_" + p); };
        auto card = [&](const QString &p) { return findItem(window->contentItem(), "providerCard_" + p); };
        auto deltaInsideCard = [&](const QString &p) {
            auto d = delta(p), c = card(p);
            if (!d || !c) return false;
            const QRectF bounds = d->mapRectToItem(c, QRectF(QPointF(), d->size()));
            return QRectF(QPointF(), c->size()).contains(bounds);
        };

        // 1. All 4 providers render their credits pill cleanly, and Codex's redundant
        // status-only credits bucket is deduplicated from the meter grid.
        QTRY_VERIFY(badge("Codex") && badge("Codex")->isVisible());
        QCOMPARE(value("Codex")->property("text").toString(), QString("56,222.03"));
        QCOMPARE(value("Claude")->property("text").toString(), QString("$25.00"));
        QCOMPARE(value("Antigravity")->property("text").toString(), QString("2,500"));
        QCOMPARE(value("Grok")->property("text").toString(), QString("$20.02"));
        QVERIFY(!findItem(window->contentItem(), "meter_Codex_credits"));
        QTest::qWait(80);
        // First-ever baseline does not trigger spurious animations.
        QVERIFY(!delta("Codex")->property("running").toBool());
        QVERIFY(!delta("Claude")->property("running").toBool());

        const QString capture = qEnvironmentVariable("HEADROOM_TEST_CAPTURE_DIR");
        if (!capture.isEmpty()) {
            QDir().mkpath(capture);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("credits-steady-%1.png").arg(size.width()))));
        }

        // 2. While hidden, multiple polls reduce balances. Upon reopening, the
        // accumulated delta animates once and commits the new baseline.
        window->hide();
        QTRY_VERIFY(!window->property("presentingNotifications").toBool());
        controller.replaceSnapshot(buildSnapshot(56210.03, 2400, 2500.0, 2002));
        controller.replaceSnapshot(buildSnapshot(56197.03, 2350, 2500.0, 2002));
        QTest::qWait(50);
        QVERIFY(!delta("Codex")->property("running").toBool());

        window->show(); window->requestActivate();
        QVERIFY(QTest::qWaitForWindowExposed(window));
        QTRY_VERIFY(delta("Codex")->property("running").toBool());
        QCOMPARE(delta("Codex")->property("text").toString(), QString::fromUtf8("\u221225"));
        QTRY_VERIFY(delta("Claude")->property("running").toBool());
        QCOMPARE(delta("Claude")->property("text").toString(), QString::fromUtf8("\u2212$1.50"));
        QVERIFY(!delta("Antigravity")->property("running").toBool());
        QVERIFY(deltaInsideCard("Codex"));
        QVERIFY(deltaInsideCard("Claude"));
        if (!capture.isEmpty()) {
            QTest::qWait(180);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("credits-delta-minus-%1.png").arg(size.width()))));
        }
        QTRY_VERIFY(!delta("Codex")->property("running").toBool());
        QTRY_VERIFY(!delta("Claude")->property("running").toBool());

        // Closing and immediately reopening with no change must not replay animations.
        window->hide();
        window->show(); window->requestActivate();
        QTest::qWait(100);
        QVERIFY(!delta("Codex")->property("running").toBool());
        QVERIFY(!delta("Claude")->property("running").toBool());

        // 3. Live balance increase while actively viewing animates immediately in green.
        controller.replaceSnapshot(buildSnapshot(56297.03, 2850, 2500.0, 2002));
        QTRY_VERIFY(delta("Codex")->property("running").toBool());
        QCOMPARE(delta("Codex")->property("text").toString(), QString("+100"));
        QTRY_VERIFY(delta("Claude")->property("running").toBool());
        QCOMPARE(delta("Claude")->property("text").toString(), QString("+$5.00"));
        if (!capture.isEmpty()) {
            QTest::qWait(180);
            QVERIFY(window->grabWindow().save(QDir(capture).filePath(QString("credits-delta-plus-%1.png").arg(size.width()))));
        }
        QTRY_VERIFY(!delta("Codex")->property("running").toBool());
        QTRY_VERIFY(!delta("Claude")->property("running").toBool());

        // 4. Drop to zero animates negative delta cleanly and collapses the slot to zero.
        controller.replaceSnapshot(buildSnapshot(56297.03, 2850, 0.0, 2002));
        QTRY_VERIFY(!badge("Antigravity")->isVisible());
        QTRY_VERIFY(delta("Antigravity")->property("running").toBool());
        QCOMPARE(delta("Antigravity")->property("text").toString(), QString::fromUtf8("\u22122,500"));
        QVERIFY(deltaInsideCard("Antigravity"));
        QTRY_VERIFY(!delta("Antigravity")->property("running").toBool());
        auto agyHeader = findItem(window->contentItem(), "providerHeader_Antigravity"); QVERIFY(agyHeader);
        auto agyIdentity = findItem(window->contentItem(), "providerIdentityGroup_Antigravity"); QVERIFY(agyIdentity);
        QTRY_COMPARE(agyHeader->size(), agyIdentity->size());

        window->hide();
    }

private:
    static QString helperName() {
#ifdef Q_OS_WIN
        return QStringLiteral("bin/headroom-cli.exe");
#else
        return QStringLiteral("bin/headroom-cli");
#endif
    }
    static QString hostPlatform() {
#if defined(Q_OS_WIN)
        return QStringLiteral("windows_amd64");
#elif defined(Q_OS_MACOS)
        return QStringLiteral("darwin_arm64");
#else
        return QStringLiteral("linux_amd64");
#endif
    }
    static QJsonObject agyDirectory(const QString &platform, const QString &installDir) {
        return patchedDirectory(TestProviders::directory(), "antigravity", {{"enabled", true}, {"cli", QJsonObject{
            {"command", "agy"}, {"state", "missing"}, {"version", QJsonValue::Null}, {"installable", true},
            {"platform", platform}, {"install_dir", installDir}, {"install_command", "headroom providers install antigravity"}}}});
    }
};
// Answers one SSH receiver frame when this binary stands in for ssh.
int replyToSshFrame() {
    QFile input, output;
    if (!input.open(stdin, QIODevice::ReadOnly) || !output.open(stdout, QIODevice::WriteOnly)) return 2;
    const auto frame = QJsonDocument::fromJson(input.readAll()).object();
    const auto method = frame.value("method").toString(), path = frame.value("path").toString();
    QByteArray body;
    QFile directory(qEnvironmentVariable("HEADROOM_UI_SSH_DIRECTORY"));
    if (method == "GET" && path == "/api/v1/usage") body = TestUsage::snapshot();
    else if (method == "GET" && path == "/api/v1/providers" && directory.open(QIODevice::ReadOnly)) body = directory.readAll();
    else return 2;
    const auto reply = TestProviders::json({{"schema", 1}, {"status", 200}, {"body", QString::fromLatin1(body.toBase64())}}) + '\n';
    return output.write(reply) == reply.size() && output.flush() ? 0 : 2;
}
int main(int argc, char **argv) {
    for (int i = 1; i + 2 < argc; ++i)
        if (std::strcmp(argv[i], "--") == 0 && i + 3 == argc && std::strcmp(argv[argc - 1], "usage-server --ssh-stdio") == 0) {
            QCoreApplication app(argc, argv);
            return replyToSshFrame();
        } QQuickStyle::setStyle("Basic"); QQuickWindow::setDefaultAlphaBuffer(true); QApplication app(argc, argv); app.setPalette(headroomPalette()); app.setApplicationVersion(HEADROOM_VERSION); UiTest test; return QTest::qExec(&test, argc, argv); }
#include "test_ui.moc"
