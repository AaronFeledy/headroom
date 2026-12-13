import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ApplicationWindow {
    id: window
    width: 539; height: 940; minimumWidth: 460; minimumHeight: 420
    visible: !startHidden
    title: "Headroom"
    flags: Qt.FramelessWindowHint | (trayAvailable ? Qt.Tool | Qt.WindowStaysOnTopHint : Qt.Window)
    color: "transparent"
    background: Rectangle { color: Theme.background; radius: Theme.windowRadius; antialiasing: true }
    font.family: "Inter"
    property bool compact: width < 700
    property string filter: "All providers"
    property var state: backend.state
    readonly property string desktopUpdateLabel: {
        if (updateService.updateMethod !== "automatic") return ""
        switch (updateService.state) {
        case "available": return "↑ Update available"
        case "downloading": return "Downloading…"
        case "staged": return updateService.latestVersion === appInfo.applicationVersion
            ? "↑ Restart to apply" : "↑ Restart to update"
        case "applying": return "Applying update…"
        case "failed": return "Update needs attention"
        default: return ""
        }
    }
    property bool serverOffline: state.status === "offline"
    // Cards may show a clearly labelled stale reading; health, attention, and
    // the tray only ever use the raw server model.
    property var providers: backend.displayProviders
    property var liveProviders: backend.visibleProviders
    property var providerDirectory: backend.providerStatus
    property var shownProviders: providers.filter(p => filter === "All providers" || p.provider_name === filter)
    function providerKey(row) {
        return row.account && row.account.id
            ? (row.provider_type || row.provider_name) + ":" + row.account.id
            : row.provider_name
    }
    // Cards update in place by row key so expanded details and meter animations survive polls.
    ListModel { id: shownProviderModel }
    function syncShownProviders() {
        const list = shownProviders
        const wanted = Object.create(null)
        for (let i = 0; i < list.length; ++i) wanted[providerKey(list[i])] = true
        for (let i = shownProviderModel.count - 1; i >= 0; --i) {
            if (!wanted[shownProviderModel.get(i).key]) shownProviderModel.remove(i)
        }
        for (let i = 0; i < list.length; ++i) {
            const key = providerKey(list[i])
            let existing = -1
            for (let j = i; j < shownProviderModel.count; ++j) {
                if (shownProviderModel.get(j).key === key) { existing = j; break }
            }
            if (existing >= 0) {
                if (existing !== i) shownProviderModel.move(existing, i, 1)
                shownProviderModel.set(i, {key: key, entry: list[i]})
            } else {
                shownProviderModel.insert(i, {key: key, entry: list[i]})
            }
        }
        while (shownProviderModel.count > list.length) shownProviderModel.remove(shownProviderModel.count - 1)
    }
    onShownProvidersChanged: syncShownProviders()
    Component.onCompleted: if (shownProviderModel.count === 0) syncShownProviders()
    // A ready server that lists providers but has no card to show.
    readonly property bool accountsEmpty: window.state.status === "ready"
        && providers.length === 0 && providerDirectory.length > 0
    // A ready server with no rows that hasn't answered yet for its provider list.
    readonly property bool providersPending: window.state.status === "ready"
        && providers.length === 0 && providerDirectory.length === 0 && backend.providersCapability === "unknown"
    readonly property var absentProviders: providerDirectory.filter(row => row.status === "not_found" && !row.hidden)
    readonly property int hiddenProviderCount: providerDirectory.filter(row => row.hidden).length
    readonly property int offProviderCount: providerDirectory.filter(row => row.status === "off").length
    // Why no card shows: "off", "waiting", "not_found", or "hidden".
    readonly property string emptyState: {
        if (!accountsEmpty) return ""
        if (offProviderCount === providerDirectory.length) return "off"
        if (providerDirectory.every(row => row.status === "off" || row.status === "waiting")) return "waiting"
        return absentProviders.length > 0 ? "not_found" : "hidden"
    }
    property int healthy: liveProviders.filter(p => p.is_success).length
    property int concernLevel: {
        window.state // Update severity as time advances, even between polls.
        let level = 0
        for (const p of providers) {
            if (p.stale) continue
            if (!p.is_success) level = 3
            else for (const b of p.buckets) level = Math.max(level, backend.concern(p.provider_name, b).severity)
        }
        return level
    }
    property int attention: {
        window.state
        return providers.filter(p => !p.stale && (!p.is_success || p.buckets.some(b => backend.concern(p.provider_name, b).severity > 0))).length
    }
    property string nextReset: {
        window.state
        let earliest = null
        let earliestMs = Infinity
        const now = Date.now()
        for (const p of liveProviders) {
            for (const b of p.buckets) {
                if (!b.resets_at) continue
                const ms = Date.parse(b.resets_at)
                if (Number.isFinite(ms) && ms > now && ms < earliestMs) {
                    earliestMs = ms
                    earliest = b.resets_at
                }
            }
        }
        return earliest ? backend.countdown(earliest).replace("Resets in ", "") : "—"
    }
    property var refreshStatus: backend.refreshStatus
    onClosing: function(close) { if (trayAvailable) { close.accepted = false; hide() } }
    onProvidersChanged: { if (filter !== "All providers" && !providers.some(p => p.provider_name === filter)) filter = "All providers" }
    readonly property bool presentingNotifications: visible && active && visibility !== Window.Minimized
        && !settings.visible && !diagnostics.visible && !filterMenu.visible && !resetOptions.visible
        && !notificationPopup.visible && !dashboardMenu.visible && !meterDisplayMenu.visible
    onPresentingNotificationsChanged: if (presentingNotifications) Qt.callLater(presentNotifications)
    onVisibleChanged: {
        if (!visible) {
            notificationReveal.stop(); notificationReveal.requestedEvent = null
            notificationPopup.close()
            backend.notifications.endPresentation()
        }
        else if (!settings.opened && !diagnostics.opened && !filterMenu.opened && !resetOptions.opened)
            restoreEscapeFocus()
    }
    onVisibilityChanged: if (window.visibility === Window.Minimized) {
        notificationPopup.close()
        backend.notifications.endPresentation()
    }
    function findNotificationItem(root, name) {
        if (root.objectName === name) return root
        for (let child of root.children) {
            const found = findNotificationItem(child, name)
            if (found) return found
        }
        return null
    }
    function revealNotification(event, explicit) {
        if (event.target === "desktopUpdate") {
            if (explicit) settings.openUpdates()
            return
        }
        if (filter !== "All providers") {
            filter = "All providers"
            notificationReveal.requestedEvent = event
            notificationReveal.restart()
            return
        }
        const item = findNotificationItem(providerRows, event.target)
        if (!item || !item.visible) return // Activity details remain available when a meter disappears.
        const point = item.mapToItem(scroll.contentItem, 0, 0)
        // Leave room above the reset counter for its rising delta animation.
        const topSpace = event.target.startsWith("bankedResets_") ? 88 : 18
        scroll.contentItem.contentY = Math.max(0, Math.min(point.y + scroll.contentItem.contentY - topSpace,
            scroll.contentHeight - scroll.availableHeight))
    }
    function presentNotifications() {
        if (!presentingNotifications || backend.notifications.unreadCount === 0) return
        backend.notifications.present()
    }
    Timer {
        id: notificationReveal
        property var requestedEvent: null
        // Explicit activity navigation may change the provider filter.
        // Reveal after card geometry settles, especially in compact windows.
        interval: 50
        onTriggered: {
            const event = requestedEvent
            requestedEvent = null
            if (window.presentingNotifications && event)
                window.revealNotification(event, false)
        }
    }
    Connections {
        target: backend.notifications
        function onPendingChanged() { Qt.callLater(window.presentNotifications) }
    }
    function restoreEscapeFocus() {
        window.requestActivate()
        escapeFocus.forceActiveFocus()
    }
    function dismissOverlayOrHide() {
        if (meterDisplayMenu.visible) meterDisplayMenu.close()
        else if (notificationPopup.opened) notificationPopup.close()
        else if (resetOptions.opened) resetOptions.close()
        else if (settings.opened) settings.close()
        else if (diagnostics.opened) diagnostics.close()
        else if (filterMenu.opened) filterMenu.close()
        else if (dashboardMenu.opened) dashboardMenu.close()
        else if (trayAvailable) window.hide()
    }
    Action { id: refreshAction; objectName: "refreshAction"; text: "Refresh usage"; shortcut: "Ctrl+R"; enabled: !window.state.loading && window.refreshStatus.retrySeconds === 0; onTriggered: backend.requestRefresh() }
    Action { id: settingsAction; objectName: "settingsAction"; text: "Settings"; shortcut: "Ctrl+,"; onTriggered: settings.open() }
    Action { id: quitAction; objectName: "quitAction"; text: "Quit Headroom"; shortcut: "Ctrl+Q"; onTriggered: Qt.quit() }
    readonly property Menu meterDisplayMenu: Menu {
        objectName: "meterDisplayMenu"
        palette.window: Theme.surface; palette.windowText: Theme.foreground
        palette.light: Theme.selection; palette.midlight: Theme.selection
        palette.mid: Theme.selection; palette.dark: Theme.comment
        onClosed: window.restoreEscapeFocus()
        MenuItem {
            text: backend.settings.showRemaining ? "Show percent used on all meters" : "Show percent left on all meters"
            onTriggered: backend.setShowRemaining(!backend.settings.showRemaining)
        }
    }
    Menu {
        id: dashboardMenu; objectName: "dashboardMenu"
        palette.window: Theme.surface; palette.windowText: Theme.foreground
        palette.light: Theme.selection; palette.midlight: Theme.selection
        palette.mid: Theme.selection; palette.dark: Theme.comment
        separatorsCollapsible: true
        onClosed: restoreEscapeFocus()
        MenuItem { action: refreshAction }
        MenuItem { action: settingsAction }
        MenuSeparator { }
        MenuItem { action: quitAction }
    }
    Item { id: escapeFocus; objectName: "escapeFocus"; width: 0; height: 0; focus: true; activeFocusOnTab: false }
    SettingsPanel { id: settings; objectName: "settingsPanel"; onDiagnosticsRequested: diagnostics.open(); onClosed: restoreEscapeFocus() }
    DiagnosticsPanel { id: diagnostics; objectName: "diagnosticsPanel"; onClosed: restoreEscapeFocus() }

    Popup {
        id: notificationPopup; objectName: "notificationPopup"
        parent: Overlay.overlay
        x: window.compact ? 16 : 24
        y: Math.max(12, window.height - stickyFooter.height - height - 8)
        width: Math.min(380, parent.width - 32)
        height: Math.min(activityBody.implicitHeight + padding * 2, Math.max(80, window.height - stickyFooter.height - 24))
        padding: 16; focus: true
        closePolicy: Popup.CloseOnEscape | Popup.CloseOnPressOutside
        onClosed: restoreEscapeFocus()
        background: Rectangle { color: Theme.surface; radius: 12; border.color: Theme.comment }
        contentItem: ScrollView {
            id: activityScroll
            clip: true; contentWidth: availableWidth
            ScrollBar.horizontal.policy: ScrollBar.AlwaysOff
            ColumnLayout {
                id: activityBody
                width: activityScroll.availableWidth; spacing: 8
                Text { text: "Recent activity"; color: Theme.foreground; font.pixelSize: 14; font.weight: Font.DemiBold }
                Repeater {
                    model: backend.notifications.presented
                    ActionButton {
                        required property var modelData
                        objectName: "notificationEvent_" + modelData.target
                        Layout.fillWidth: true; quiet: true
                        implicitHeight: contentItem.implicitHeight + 16
                        Accessible.name: modelData.title
                        Accessible.description: modelData.message
                        contentItem: ColumnLayout {
                            spacing: 4
                            Text {
                                text: modelData.title + " →"; textFormat: Text.PlainText
                                Layout.fillWidth: true; wrapMode: Text.WordWrap
                                color: Theme.foreground; font.pixelSize: 12
                            }
                            Text {
                                text: modelData.message; textFormat: Text.PlainText
                                Layout.fillWidth: true; wrapMode: Text.WordWrap
                                color: Theme.muted; font.pixelSize: 11
                            }
                        }
                        onClicked: {
                            const event = modelData
                            notificationPopup.close()
                            Qt.callLater(function() { window.revealNotification(event, true) })
                        }
                    }
                }
            }
        }
    }

    // IMPORTANT: DO NOT test this popup's choices, their endpoint, or any code
    // that might trigger a reset: doing so can burn a very valuable reset.
    // This restriction belongs in source and skip-only tests, never in UI copy.
    ResetOptions {
        id: resetOptions
        objectName: "resetOptions"
        parent: Overlay.overlay
        action: backend.resetAction
        deadlineLabel: backend.resetTimeLabel(action.windowEndsAt || "")
        onClosed: { backend.cancelResetConfirmation(); restoreEscapeFocus() }
        onUsagePageRequested: Qt.openUrlExternally(claude ? "https://claude.ai/settings/usage" : "https://chatgpt.com/codex/settings/usage")
        onUseNowRequested: backend.consumeReset()
        onKindSelected: function(kind) { backend.selectResetKind(kind) }
        onAutomaticRequested: backend.scheduleReset()
        onCancelAutomaticRequested: backend.cancelScheduledReset()
    }

    ColumnLayout {
        anchors.fill: parent; spacing: 0
        ScrollView {
            id: scroll; objectName: "meterScroll"
            ContextMenu.menu: dashboardMenu
            Layout.fillWidth: true; Layout.fillHeight: true; contentWidth: availableWidth; clip: true
            // Keep scrolling content inside the rounded top edge without a full-window texture mask.
            Layout.topMargin: Theme.windowRadius
            ScrollBar.horizontal.policy: ScrollBar.AlwaysOff
            ColumnLayout {
                width: scroll.availableWidth; spacing: 0
                ColumnLayout {
                    Layout.fillWidth: true; Layout.margins: window.compact ? 16 : 24
                    Layout.topMargin: (window.compact ? 16 : 24) - Theme.windowRadius; spacing: 12
                    ColumnLayout {
                        id: providerRows; objectName: "providerRows"
                        visible: window.providers.length > 0
                        Layout.fillWidth: true; spacing: 12
                        Repeater {
                            model: shownProviderModel
                            ProviderCard {
                                required property var entry
                                provider: entry; offline: window.serverOffline; Layout.fillWidth: true
                                notificationViewport: scroll
                                presentingNotifications: window.presentingNotifications && !notificationReveal.running
                                onResetRequested: if (backend.prepareReset(name)) resetOptions.open()
                            }
                        }
                    }
                    Rectangle {
                        objectName: "connectionPlaceholder"
                        visible: window.providers.length === 0 && !window.accountsEmpty
                        Layout.fillWidth: true; implicitHeight: 300; radius: 12; color: Theme.surface
                        border.color: window.serverOffline ? Theme.red : Theme.selection
                        ColumnLayout {
                            anchors.centerIn: parent; width: parent.width - 50; spacing: 18
                            AnimatedImage {
                                objectName: "connectingIndicator"
                                visible: window.state.status === "connecting" || window.providersPending
                                Layout.preferredWidth: 28; Layout.preferredHeight: 28; Layout.alignment: Qt.AlignHCenter
                                source: "loading.svg"; sourceSize: Qt.size(28, 28)
                                playing: visible && !Theme.reducedMotion && !captureMode
                                loops: AnimatedImage.Infinite; finishBehavior: AnimatedImage.FinishAtInitialFrame
                            }
                            Text { objectName: "connectionTitle"; text: window.providersPending ? "Checking your providers" : window.state.status === "ready" ? "No providers enabled" : window.state.status === "connecting" ? (backend.settings.mode === "local" ? "Preparing your local server" : "Connecting to your server") : "Connect your usage server"; color: Theme.foreground; font.pixelSize: 24; font.weight: Font.Medium; Layout.alignment: Qt.AlignHCenter }
                            Text { text: window.providersPending ? "Headroom is asking the server which providers are turned on." : window.state.status === "ready" ? "Enable providers on your backend to see their usage here." : window.state.status === "connecting" || window.state.status === "offline" ? window.state.message : "Bring Claude, ChatGPT, Cursor, Grok, OpenCode Go, Muse Code, Antigravity, and Muse into view."; color: Theme.muted; font.pixelSize: 13; horizontalAlignment: Text.AlignHCenter; wrapMode: Text.WordWrap; Layout.fillWidth: true }
                            ActionButton { objectName: "connectionAction"; visible: !window.providersPending; text: window.state.status === "connecting" ? (backend.settings.mode === "local" ? "Preparing…" : "Connecting…") : window.state.status === "offline" ? "Connection settings →" : "Connect your backend →"; accent: true; Layout.alignment: Qt.AlignHCenter; onClicked: settings.open() }
                        }
                    }
                    Rectangle {
                        objectName: "emptyAccountsPanel"
                        visible: window.accountsEmpty
                        Layout.fillWidth: true
                        implicitHeight: emptyAccountsBody.implicitHeight + 48
                        radius: 12; color: Theme.surface
                        border.color: Theme.selection
                        ColumnLayout {
                            id: emptyAccountsBody
                            anchors { left: parent.left; right: parent.right; top: parent.top; margins: 24 }
                            spacing: 14
                            Text {
                                objectName: "emptyAccountsTitle"
                                text: window.emptyState === "off" ? "No providers are turned on"
                                    : window.emptyState === "waiting" ? "Getting the first reading"
                                    : window.emptyState === "hidden" ? "All cards are hidden"
                                    : "No AI accounts found yet"
                                color: Theme.foreground; font.pixelSize: 22; font.weight: Font.Medium
                                Layout.fillWidth: true; wrapMode: Text.WordWrap
                            }
                            Text {
                                objectName: "emptyAccountsBody"
                                text: window.emptyState === "off" ? "Turn on the providers you use and their cards appear here."
                                    : window.emptyState === "waiting" ? "A card appears here after the server reads each provider for the first time."
                                    : window.emptyState === "hidden" ? "Show the cards you want from Settings."
                                    : "Headroom adds a card for each service you're signed in to "
                                        + (backend.settings.mode === "local" ? "on this computer" : "on the server")
                                        + ". Sign in to one of these and it appears here automatically."
                                color: Theme.muted; font.pixelSize: 13
                                Layout.fillWidth: true; wrapMode: Text.WordWrap
                            }
                            Repeater {
                                model: window.absentProviders
                                Rectangle {
                                    required property var modelData
                                    objectName: "emptyProvider_" + modelData.provider_name
                                    Layout.fillWidth: true
                                    implicitHeight: emptyProviderBody.implicitHeight + 20
                                    radius: 9; color: Theme.inset
                                    ColumnLayout {
                                        id: emptyProviderBody
                                        anchors { left: parent.left; right: parent.right; top: parent.top; margins: 10 }
                                        spacing: 6
                                        Text {
                                            text: modelData.display_name; textFormat: Text.PlainText
                                            color: Theme.foreground; font.pixelSize: 13; font.weight: Font.Medium
                                        }
                                        RowLayout {
                                            visible: modelData.command.length > 0
                                            Layout.fillWidth: true; spacing: 8
                                            Rectangle {
                                                Layout.fillWidth: true; implicitHeight: 26; radius: 6
                                                color: Theme.background; border.color: Theme.selection
                                                Text {
                                                    objectName: "emptyProviderCommand_" + modelData.provider_name
                                                    anchors.fill: parent; anchors.leftMargin: 8; anchors.rightMargin: 8
                                                    text: modelData.command; textFormat: Text.PlainText
                                                    color: Theme.muted; font.family: Theme.monospaceFamily; font.pixelSize: 11
                                                    elide: Text.ElideRight; verticalAlignment: Text.AlignVCenter
                                                }
                                            }
                                            ActionButton {
                                                objectName: "emptyProviderCopy_" + modelData.provider_name
                                                text: "Copy"; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                                Accessible.name: "Copy sign-in command for " + modelData.display_name
                                                onClicked: backend.copyText(modelData.command)
                                            }
                                        }
                                        ActionButton {
                                            objectName: "emptyProviderOpen_" + modelData.provider_name
                                            visible: modelData.url.length > 0
                                            text: "Open " + modelData.site; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                            Accessible.name: text
                                            onClicked: Qt.openUrlExternally(modelData.url)
                                        }
                                        // Only a row with nothing else to offer; a command already says how to sign in.
                                        Text {
                                            objectName: "emptyProviderConnect_" + modelData.provider_name
                                            visible: modelData.command.length === 0 && modelData.url.length === 0 && text.length > 0
                                            Layout.fillWidth: true
                                            text: modelData.connect_lines.join("\n"); textFormat: Text.PlainText
                                            color: Theme.muted; font.pixelSize: 11; wrapMode: Text.WordWrap
                                        }
                                    }
                                }
                            }
                            Text {
                                objectName: "emptyProvidersOff"
                                visible: window.emptyState === "not_found" && window.offProviderCount > 0
                                text: window.offProviderCount + (window.offProviderCount === 1 ? " more is off" : " more are off")
                                color: Theme.muted; font.pixelSize: 13
                            }
                            Flow {
                                Layout.fillWidth: true; Layout.preferredHeight: childrenRect.height; spacing: 8
                                ActionButton {
                                    objectName: "emptyManageProviders"
                                    text: window.emptyState === "hidden" ? "Show cards in Settings" : "Manage providers"
                                    accent: window.emptyState === "off" || window.emptyState === "hidden"
                                    onClicked: settings.openProviders()
                                }
                                ActionButton {
                                    objectName: "emptyProvidersHidden"
                                    visible: window.emptyState === "not_found" && window.hiddenProviderCount > 0
                                    text: window.hiddenProviderCount + " hidden · Show in Settings"
                                    quiet: true
                                    onClicked: settings.openProviders()
                                }
                            }
                        }
                    }
                }
            }
        }
        Rectangle {
            id: stickyFooter; objectName: "stickyFooter"
            Layout.fillWidth: true; implicitHeight: footerBody.implicitHeight + 24
            color: Theme.inset; radius: Theme.windowRadius; antialiasing: true
            Rectangle { anchors.top: parent.top; width: parent.width; height: parent.radius; color: parent.color }
            Rectangle { objectName: "footerBorder"; anchors.top: parent.top; width: parent.width; height: 1; color: window.serverOffline ? Theme.red : Theme.selection }
            ColumnLayout {
                id: footerBody
                anchors { left: parent.left; right: parent.right; top: parent.top; margins: window.compact ? 16 : 24; topMargin: 12 }
                spacing: 10
                Text {
                    objectName: "offlineBanner"
                    visible: window.state.status === "offline"
                    Layout.fillWidth: true; wrapMode: Text.WordWrap
                    text: window.state.message + (window.providers.some(p => p.stale) ? " Last readings are retained." : "")
                    textFormat: Text.PlainText; color: Theme.red; font.pixelSize: 11
                }
                RowLayout {
                    Layout.fillWidth: true; spacing: window.compact ? 8 : 12
                    ToolButton {
                        id: notificationButton; objectName: "notificationButton"
                        readonly property bool hasActivity: backend.notifications.presented.length > 0
                        Layout.preferredWidth: 26; Layout.preferredHeight: 26
                        padding: 0; enabled: hasActivity; activeFocusOnTab: enabled
                        Accessible.name: "Recent activity"
                        Accessible.description: "Open notification details without changing the dashboard"
                        contentItem: Image { source: "../headroom.svg"; sourceSize.width: 26; sourceSize.height: 26 }
                        background: Rectangle { color: notificationButton.hovered ? Theme.selection : "transparent"; radius: 5 }
                        Rectangle {
                            objectName: "notificationActivityDot"
                            visible: notificationButton.hasActivity
                            anchors { right: parent.right; top: parent.top }
                            width: 7; height: 7; radius: 3.5
                            color: Theme.cyan; border.width: 1; border.color: Theme.inset
                        }
                        ToolTip.visible: hovered || activeFocus
                        ToolTip.text: "Recent activity"
                        onClicked: notificationPopup.open()
                    }
                    Item {
                        id: brandingArea
                        Layout.fillWidth: true
                        readonly property bool hasUpdates: desktopUpdateIndicator.visible || serverUpdateIndicator.visible
                        // Size the indicators against the brand title, never against brandLabels, so the
                        // status line can claim the leftover width without creating a binding loop.
                        readonly property real indicatorsWidth: hasUpdates
                            ? Math.min(updateIndicators.implicitWidth,
                                Math.max(updateIndicators.Layout.minimumWidth, width - brandTitle.implicitWidth - 10))
                            : 0
                        Layout.minimumWidth: brandTitle.implicitWidth + (hasUpdates ? updateIndicators.Layout.minimumWidth + 10 : 0)
                        implicitWidth: brandTitle.implicitWidth + (hasUpdates ? updateIndicators.implicitWidth + 10 : 0)
                        // Keep even-sized controls on the same pixel-aligned center.
                        implicitHeight: Math.ceil(Math.max(brandLabels.implicitHeight, hasUpdates ? updateIndicators.implicitHeight : 0) / 2) * 2
                        ColumnLayout {
                            id: brandLabels
                            anchors.left: parent.left
                            anchors.verticalCenter: parent.verticalCenter
                            anchors.alignWhenCentered: false
                            width: brandingArea.hasUpdates
                                ? Math.max(brandTitle.implicitWidth, brandingArea.width - brandingArea.indicatorsWidth - 10)
                                : parent.width
                            spacing: 1
                            Text {
                                id: brandTitle; objectName: "footerBrandTitle"
                                text: "headroom"; font.pixelSize: 14; font.weight: Font.DemiBold; color: Theme.foreground
                            }
                            Text {
                                id: footerStatus; objectName: "footerStatus"
                                Layout.fillWidth: true; elide: Text.ElideRight; font.pixelSize: 10
                                text: window.state.status === "offline" ? (backend.retrySeconds > 0 ? "Offline · retry in " + backend.retrySeconds + "s" : "Offline · use Refresh to retry") : window.refreshStatus.notice ? window.refreshStatus.notice : window.state.loading ? "Refreshing…" : window.state.status === "connecting" ? window.state.message : window.state.status === "ready" ? window.state.updated : "Not connected"
                                color: window.state.status === "offline" ? Theme.red : Theme.muted
                                HoverHandler { id: statusHover }
                                ToolTip.visible: statusHover.hovered
                                ToolTip.text: footerStatus.text + "\n" + window.healthy + " / " + window.providers.length + " providers online · Next reset in " + window.nextReset
                            }
                        }
                        RowLayout {
                            id: updateIndicators
                            anchors.left: brandLabels.right
                            anchors.leftMargin: 10
                            anchors.verticalCenter: parent.verticalCenter
                            anchors.alignWhenCentered: false
                            spacing: 6
                            Layout.minimumWidth: (desktopUpdateIndicator.visible ? 28 : 0)
                                + (serverUpdateIndicator.visible ? 28 : 0)
                                + (desktopUpdateIndicator.visible && serverUpdateIndicator.visible ? spacing : 0)
                            width: brandingArea.indicatorsWidth
                            UpdateIndicator {
                                id: desktopUpdateIndicator; objectName: "desktopUpdateIndicator"
                                Layout.fillWidth: true
                                Layout.minimumWidth: 28
                                Layout.maximumWidth: implicitWidth
                                notificationTarget: "desktopUpdate"
                                presentingNotifications: window.presentingNotifications && !notificationReveal.running
                                visible: window.desktopUpdateLabel.length > 0
                                text: window.desktopUpdateLabel
                                needsAttention: updateService.state === "failed"
                                detail: updateService.statusText
                                Accessible.name: "Headroom: " + text
                                onClicked: settings.openUpdates()
                            }
                            UpdateIndicator {
                                id: serverUpdateIndicator; objectName: "serverUpdateIndicator"
                                Layout.fillWidth: true
                                Layout.minimumWidth: 28
                                Layout.maximumWidth: implicitWidth
                                visible: appInfo.serverUpdateNotice.length > 0
                                text: remoteUpdateService.busy ? "Updating server…"
                                    : remoteUpdateService.state === "failed" ? "Server update needs attention"
                                    : "↑ Server update available"
                                needsAttention: remoteUpdateService.state === "failed"
                                detail: appInfo.serverUpdateNotice
                                Accessible.name: text
                                onClicked: settings.openUpdates()
                            }
                        }
                    }
                    Text {
                        visible: !window.compact && window.attention > 0
                        text: window.attention + (window.attention === 1 ? " needs attention" : " need attention"); color: backend.warningColor(window.concernLevel); font.pixelSize: 11
                    }
                    ActionButton {
                        objectName: "providerFilter"
                        visible: window.providers.length > 0
                        text: backend.displayName(window.filter) + " ⌄"; quiet: true; font.pixelSize: 11
                        Accessible.name: "Filter providers"
                        onClicked: filterMenu.open()
                        Menu {
                            id: filterMenu; objectName: "providerFilterMenu"
                            y: -height - 8
                            closePolicy: Popup.CloseOnPressOutside
                            onClosed: restoreEscapeFocus()
                            Instantiator {
                                model: ["All providers"].concat(window.providers.map(p => p.provider_name))
                                delegate: MenuItem {
                                    required property string modelData
                                    text: backend.displayName(modelData); checkable: true; checked: window.filter === modelData
                                    onTriggered: { window.filter = modelData; scroll.contentItem.contentY = 0 }
                                }
                                onObjectAdded: (index, object) => filterMenu.insertItem(index, object)
                                onObjectRemoved: (index, object) => filterMenu.removeItem(object)
                            }
                        }
                    }
                    ActionButton {
                        objectName: "refreshButton"
                        action: refreshAction; text: window.state.loading ? "" : "↻"
                        implicitWidth: 34; implicitHeight: 34; quiet: true; Accessible.name: "Refresh usage"
                        AnimatedImage {
                            objectName: "refreshIndicator"
                            anchors.centerIn: parent; width: 18; height: 18
                            source: "loading.svg"; sourceSize: Qt.size(18, 18)
                            visible: window.state.loading; playing: visible && !Theme.reducedMotion && !captureMode
                            loops: AnimatedImage.Infinite; finishBehavior: AnimatedImage.FinishAtInitialFrame
                        }
                    }
                    ActionButton { objectName: "settingsButton"; action: settingsAction; text: "⚙"; implicitWidth: 34; implicitHeight: 34; quiet: true; Accessible.name: "Connection settings" }
                }
            }
        }
    }
    // Draw above the footer so the outline follows the entire rounded window.
    Rectangle {
        anchors.fill: parent
        z: 1
        color: "transparent"
        radius: Theme.windowRadius
        border.width: 1
        border.color: Qt.alpha(Theme.muted, 0.18)
        antialiasing: true
        enabled: false
    }

}
