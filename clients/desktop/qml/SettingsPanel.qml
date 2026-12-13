import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

Popup {
    id: panel
    // "updates" or "providers": the section to bring into view once opened.
    property string requestedSection: ""
    function focusSection(section: string) {
        const providers = section === "providers"
        const maxY = Math.max(0, settingsScroll.contentHeight - settingsScroll.availableHeight)
        settingsScroll.contentItem.contentY = Math.min(providers ? providersSection.y : aboutUpdates.y, maxY)
        if (providers) providersHeading.forceActiveFocus()
        else aboutUpdates.focusHeading()
    }
    function openSection(section: string) {
        if (opened) Qt.callLater(focusSection, section)
        else {
            requestedSection = section
            open()
        }
    }
    function openUpdates() { openSection("updates") }
    function openProviders() { openSection("providers") }
    property int selectedInterval: 60
    property var intervalValues: [15, 30, 60, 120, 300]
    readonly property var trayProviderValues: ["first", "constrained"]
    function intervalLabel(seconds) {
        if (seconds === 60) return "1 minute"
        if (seconds % 60 === 0) return (seconds / 60) + " minutes"
        return seconds + " seconds"
    }
    function hideLabel(mode: string): string {
        return mode === "pinned" ? "Hidden" : "Hidden until you sign in"
    }
    readonly property bool providersToggle: backend.state.status === "ready" && backend.providersCapability === "supported"
    // Where a provider's name starts beside its checkbox; details line up under it.
    readonly property int providerIndent: providersToggle ? 36 : 0
    // One trailing column for Hide, Show, and Copy, so statuses share a right edge.
    readonly property int providerActionWidth: 60
    // The provider whose terms notice is open, and the ID of the notice the user acknowledged.
    property string termsProviderId: ""
    property string acceptedTermsId: ""
    // The open notice as the server words it now. An acknowledgement counts only
    // for the notice it was given to, so a notice that changes asks again.
    readonly property string termsNoticeId: {
        const row = termsProviderId ? providerRows.find(row => row.id === termsProviderId) : undefined
        return row && row.terms.id ? row.terms.id : ""
    }
    readonly property bool termsAccepted: acceptedTermsId.length > 0 && acceptedTermsId === termsNoticeId
    onTermsNoticeIdChanged: acceptedTermsId = ""
    readonly property var providerRows: backend.state.status === "ready" ? backend.providerStatus
        : backend.providerStatus.filter(row => row.hidden)
    // Rows update in place, so a refresh keeps keyboard focus and an open notice.
    function syncProviderRows() {
        for (let i = 0; i < providerRows.length; ++i) {
            if (i < providerRowModel.count) providerRowModel.set(i, {entry: providerRows[i]})
            else providerRowModel.append({entry: providerRows[i]})
        }
        if (providerRowModel.count > providerRows.length)
            providerRowModel.remove(providerRows.length, providerRowModel.count - providerRows.length)
    }
    onProviderRowsChanged: {
        if (termsProviderId && backend.providerStatus.some(row => row.id === termsProviderId && row.enabled)) {
            termsProviderId = ""
            acceptedTermsId = ""
        }
        syncProviderRows()
    }
    Component.onCompleted: syncProviderRows()
    ListModel { id: providerRowModel }
    Connections {
        target: backend
        function onProviderTermsRequired(id, terms) {
            panel.termsProviderId = id
            panel.acceptedTermsId = ""
        }
    }
    function saveAndConnect() {
        error.text = backend.saveSettings({
            mode: localMode.checked ? "local" : (sshMode.checked ? "ssh" : "remote"),
            url: url.text, token: token.text, forgetToken: forget.checked, sshUrl: sshUrl.text,
            interval: panel.selectedInterval, notifications: notifications.checked,
            unusedReminders: unusedReminders.checked, shareBrowserSignIns: shareBrowser.checked,
            showRemaining: meterDisplay.currentIndex === 1,
            trayProvider: panel.trayProviderValues[trayProvider.currentIndex]
        })
        if (!error.text) { token.text = ""; panel.close() }
    }
    signal diagnosticsRequested()
    parent: Overlay.overlay
    anchors.centerIn: parent
    width: Math.min(480, parent.width - 32)
    height: Math.min(650, parent.height - 32)
    modal: true; focus: true; padding: 28
    closePolicy: Popup.CloseOnPressOutside
    background: Rectangle { color: Theme.surface; radius: 18; border.color: Theme.selection }
    Overlay.modal: Rectangle { color: Theme.overlay; radius: Theme.windowRadius }
    onClosed: {
        termsProviderId = ""
        backend.cancelProviderCliConsent()
    }
    onOpened: {
        startupService.refresh(); appInfo.refreshServer(); backend.requestProviderDirectory()
        localMode.checked = backend.settings.mode === "local"
        remoteMode.checked = backend.settings.mode === "remote"
        sshMode.checked = backend.settings.mode === "ssh"
        url.text = backend.settings.url; token.text = ""; forget.checked = false
        sshUrl.text = backend.settings.sshUrl
        selectedInterval = backend.settings.interval
        intervalValues = [15, 30, 60, 120, 300]
        if (intervalValues.indexOf(selectedInterval) < 0) intervalValues = intervalValues.concat([selectedInterval])
        interval.currentIndex = intervalValues.indexOf(selectedInterval)
        notifications.checked = backend.settings.notifications; error.text = ""
        unusedReminders.checked = backend.settings.unusedReminders
        meterDisplay.currentIndex = backend.settings.showRemaining ? 1 : 0
        trayProvider.currentIndex = Math.max(0, trayProviderValues.indexOf(backend.settings.trayProvider))
        shareBrowser.checked = backend.settings.shareBrowserSignIns
        if (requestedSection) {
            const section = requestedSection
            requestedSection = ""
            Qt.callLater(focusSection, section)
        } else {
            settingsScroll.contentItem.contentY = 0
            if (remoteMode.checked) url.forceActiveFocus()
            else if (sshMode.checked) sshUrl.forceActiveFocus()
        }
    }
    component Caption: Text { color: Theme.foreground; font.pixelSize: 12; font.weight: Font.Medium }
    component ShowProviderButton: ActionButton {
        required property string rowKey
        required property string providerLabel
        text: "Show"; quiet: true; implicitHeight: 26; font.pixelSize: 11
        Accessible.name: "Show " + providerLabel + " card"
        onClicked: backend.showProvider(rowKey)
    }
    component ConnectionMode: RadioButton {
        id: choice
        implicitHeight: 32; font.pixelSize: 12
        indicator: Rectangle {
            x: 0; y: (choice.height - height) / 2; width: 20; height: 20; radius: 10
            color: Theme.inset
            border.color: choice.checked || choice.activeFocus ? Theme.purple : Theme.muted
            border.width: choice.activeFocus ? 2 : 1
            Rectangle { anchors.centerIn: parent; width: 10; height: 10; radius: 5; color: Theme.purple; visible: choice.checked }
        }
        contentItem: Text { text: choice.text; font: choice.font; color: Theme.foreground; leftPadding: 28; verticalAlignment: Text.AlignVCenter }
    }
    component Check: CheckBox {
        id: check
        implicitHeight: 32; font.pixelSize: 12
        opacity: enabled ? 1 : 0.5
        // A brief wait for the server shouldn't flash every box.
        Behavior on opacity { enabled: !captureMode && !Theme.reducedMotion; NumberAnimation { duration: 150 } }
        indicator: Rectangle {
            x: 0; y: (check.height - height) / 2; width: 20; height: 20; radius: 5
            color: check.checked ? Theme.purple : Theme.background
            border.width: check.activeFocus ? 2 : 1
            border.color: check.activeFocus ? (check.checked ? Theme.foreground : Theme.purple) : Theme.selection
            Text { anchors.centerIn: parent; text: check.checked ? "✓" : ""; color: Theme.background; font.pixelSize: 13 }
        }
        contentItem: Text { text: check.text; textFormat: Text.PlainText; font: check.font; color: Theme.foreground; leftPadding: 30; elide: Text.ElideRight; verticalAlignment: Text.AlignVCenter }
    }
    component Choice: ComboBox {
        id: choice
        implicitWidth: 140; implicitHeight: 40
        background: Rectangle { radius: 8; color: Theme.surface; border.color: choice.activeFocus ? Theme.purple : Theme.selection }
        contentItem: Text { text: choice.displayText; color: Theme.foreground; font.pixelSize: 12; leftPadding: 12; rightPadding: 28; elide: Text.ElideRight; verticalAlignment: Text.AlignVCenter }
        indicator: Text { x: choice.width - 23; y: 12; text: "⌄"; color: Theme.muted }
        delegate: ItemDelegate {
            required property string modelData; required property int index
            width: choice.width; text: modelData
            contentItem: Text { text: modelData; color: Theme.foreground; font.pixelSize: 12 }
            background: Rectangle { color: parent.highlighted ? Theme.selection : Theme.inset }
            highlighted: choice.highlightedIndex === index
        }
        popup.closePolicy: Popup.CloseOnPressOutside
        popup.background: Rectangle { color: Theme.inset; radius: 8; border.color: Theme.selection }
    }
    component Entry: TextField {
        Layout.fillWidth: true; implicitHeight: 44; color: Theme.foreground; font.pixelSize: 13; selectByMouse: true
        placeholderTextColor: Theme.muted; leftPadding: 12; rightPadding: 12
        background: Rectangle { radius: 8; color: Theme.inset; border.color: parent.activeFocus ? Theme.purple : Theme.selection }
    }
    ColumnLayout {
        anchors.fill: parent; spacing: 12
    ScrollView {
        id: settingsScroll; objectName: "settingsScroll"
        Layout.fillWidth: true; Layout.fillHeight: true; contentWidth: availableWidth; clip: true
        ScrollBar.vertical.policy: contentHeight > availableHeight ? ScrollBar.AlwaysOn : ScrollBar.AlwaysOff
        ColumnLayout {
            width: settingsScroll.availableWidth - 12; spacing: 17
            RowLayout {
                Layout.fillWidth: true
                Text { text: "Make yourself at home"; color: Theme.foreground; font.pixelSize: 22; font.weight: Font.DemiBold; Layout.fillWidth: true }
                ActionButton { text: "×"; quiet: true; implicitWidth: 32; onClicked: panel.close(); Accessible.name: "Close settings" }
            }
            Text { text: "Connect Headroom to your usage server."; color: Theme.muted; font.pixelSize: 13 }
            Rectangle { Layout.fillWidth: true; height: 1; color: Theme.selection; Layout.topMargin: 4; Layout.bottomMargin: 4 }
            ColumnLayout { Layout.fillWidth: true; spacing: 8
                Caption { text: "CONNECTION" }
                ButtonGroup { id: connectionModes }
                Flow {
                    id: connectionModeFlow; objectName: "connectionModeFlow"
                    Layout.fillWidth: true; spacing: 8
                    Layout.preferredHeight: childrenRect.height
                    ConnectionMode { id: localMode; objectName: "localMode"; text: "Local"; ButtonGroup.group: connectionModes; Accessible.name: "Use local server" }
                    ConnectionMode { id: sshMode; objectName: "sshMode"; text: "SSH · Recommended"; ButtonGroup.group: connectionModes; Accessible.name: "Use SSH, recommended for a remote server" }
                    ConnectionMode { id: remoteMode; objectName: "remoteMode"; text: "HTTP(S)"; ButtonGroup.group: connectionModes; Accessible.name: "Connect directly over HTTP or HTTPS" }
                }
                Text {
                    Layout.fillWidth: true; wrapMode: Text.WordWrap; color: Theme.muted; font.pixelSize: 11
                    text: localMode.checked
                        ? "Use the bundled server or an existing server on this computer."
                        : sshMode.checked
                            ? "Recommended for a remote server. Uses your OpenSSH keys or agent and trusted host keys; server SSH access must be enabled."
                            : "Connect directly to an existing usage server over HTTP or HTTPS."
                }
            }
            ColumnLayout { Layout.fillWidth: true; spacing: 8
                visible: sshMode.checked
                Caption { text: "SSH ADDRESS" }
                Entry { id: sshUrl; objectName: "sshUrl"; placeholderText: "ssh://user@server.example:2222"; Accessible.name: "SSH address" }
            }
            ColumnLayout { Layout.fillWidth: true; spacing: 8
                visible: remoteMode.checked
                Caption { text: "BACKEND ADDRESS" }
                Entry { id: url; objectName: "backendUrl"; placeholderText: "http://localhost:7823"; Accessible.name: "Backend address" }
                Text { text: "The base address of your existing usage API."; color: Theme.muted; font.pixelSize: 11 }
                Text { objectName: "connectionEncryptionStatus"; text: backend.settings.connectionStatus; textFormat: Text.PlainText; Layout.fillWidth: true; wrapMode: Text.WordWrap; color: Theme.muted; font.pixelSize: 11 }
            }
            ColumnLayout { Layout.fillWidth: true; spacing: 8
                visible: remoteMode.checked
                Caption { text: "BEARER TOKEN" }
                Entry { id: token; objectName: "bearerToken"; echoMode: TextInput.Password; ContextMenu.menu: null; placeholderText: backend.settings.hasToken && (localMode.checked ? backend.settings.mode === "local" : backend.settings.mode === "remote" && url.text.trim() === backend.settings.url) ? "Saved token · leave empty to keep" : "Enter token, if your server requires one"; Accessible.name: "Bearer token" }
                Text { text: "Stored locally in your current-user settings file."; color: Theme.muted; font.pixelSize: 11 }
                Check { id: forget; visible: backend.settings.hasToken; text: "Remove saved token"; palette.windowText: Theme.foreground; font.pixelSize: 12 }
            }
            ColumnLayout { id: providersSection; Layout.fillWidth: true; spacing: 8
                Caption { id: providersHeading; objectName: "providersHeading"; text: "PROVIDERS" }
                Text {
                    objectName: "providersHint"
                    text: "Headroom shows a card for each provider it finds a sign-in for."
                    color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true; wrapMode: Text.WordWrap
                }
                Text {
                    objectName: "providersAppliesNow"
                    visible: panel.providersToggle
                    text: "Turning a provider on or off applies right away."
                    color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true; wrapMode: Text.WordWrap
                }
                Text {
                    objectName: "providersSharedNote"
                    visible: panel.providersToggle && backend.settings.mode !== "local"
                    text: "Changes apply to everyone using this server."
                    color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true; wrapMode: Text.WordWrap
                }
                Text {
                    objectName: "providersConnectHint"
                    visible: backend.state.status !== "ready"
                    text: "Connect to a server to see its providers."
                    color: Theme.muted; font.pixelSize: 12; Layout.fillWidth: true; wrapMode: Text.WordWrap
                }
                Text {
                    objectName: "providersUpdateHint"
                    visible: backend.state.status === "ready" && text.length > 0
                    text: backend.providersHint; textFormat: Text.PlainText
                    color: Theme.orange; font.pixelSize: 12; Layout.fillWidth: true; wrapMode: Text.WordWrap
                }
                ColumnLayout {
                    objectName: "providerSettingsList"
                    visible: providerSettingsRows.count > 0
                    Layout.fillWidth: true; spacing: 10
                    Repeater {
                        id: providerSettingsRows
                        model: providerRowModel
                        delegate: ColumnLayout {
                            id: row
                            required property var entry
                            readonly property bool toggle: panel.providersToggle && entry.id.length > 0
                            // A busy row shows the state it asked for until the server answers.
                            readonly property bool shownEnabled: entry.busy ? !entry.enabled : entry.enabled
                            readonly property bool connect: entry.status === "needs_sign_in" || entry.status === "not_found"
                            readonly property bool termsOpen: toggle && !entry.enabled && !!entry.terms.id
                                && panel.termsProviderId === entry.id
                            readonly property bool cliOffered: entry.cli_step === "install" || entry.cli_step === "update"
                            readonly property bool cliConsentOpen: entry.id.length > 0 && cliOffered && backend.providerCliInstall.consent_id === entry.id
                            // This row's CLI install on the current connection; "idle" when there is none.
                            readonly property string cliState: entry.id.length > 0 && backend.providerCliInstall.provider_id === entry.id
                                ? backend.providerCliInstall.state : "idle"
                            objectName: "providerSetting_" + entry.provider_name
                            Layout.fillWidth: true; spacing: 4
                            RowLayout {
                                Layout.fillWidth: true; spacing: 8
                                Check {
                                    id: enabledCheck
                                    objectName: "providerSettingEnabled_" + entry.provider_name
                                    visible: row.toggle
                                    text: entry.display_name
                                    checked: row.shownEnabled; enabled: entry.can_toggle
                                    onClicked: {
                                        backend.setProviderEnabled(entry.id, checked, "")
                                        // The click moved the box; a change that isn't sent must return it to the server's state.
                                        checked = Qt.binding(() => row.shownEnabled)
                                    }
                                }
                                Text {
                                    visible: !row.toggle
                                    text: entry.display_name; textFormat: Text.PlainText
                                    color: Theme.foreground; font.pixelSize: 12; font.weight: Font.Medium
                                    Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent; elide: Text.ElideRight
                                }
                                Item { visible: row.toggle; Layout.fillWidth: true }
                                Text {
                                    objectName: "providerSettingStatus_" + entry.provider_name
                                    text: (entry.busy ? (entry.enabled ? "Turning off…" : "Turning on…") : entry.status_text)
                                        + (entry.hidden ? "\n" + panel.hideLabel(entry.hide_mode) : "")
                                    textFormat: Text.PlainText
                                    horizontalAlignment: Text.AlignRight
                                    color: entry.hidden || entry.busy || entry.status === "off" || entry.status === "waiting" ? Theme.muted
                                        : entry.status === "connected" ? Theme.green : Theme.orange
                                    font.pixelSize: 11
                                }
                                Item {
                                    implicitWidth: panel.providerActionWidth; implicitHeight: 26
                                    ActionButton {
                                        objectName: "providerSettingHide_" + entry.provider_name
                                        anchors.fill: parent
                                        visible: entry.can_hide
                                        text: "Hide"; quiet: true; font.pixelSize: 11
                                        Accessible.name: "Hide " + entry.display_name + " card"
                                        onClicked: backend.hideProvider(entry.provider_name)
                                    }
                                    ShowProviderButton {
                                        objectName: "providerSettingShow_" + entry.provider_name
                                        anchors.fill: parent
                                        visible: entry.hidden
                                        providerLabel: entry.display_name
                                        rowKey: entry.row_key
                                    }
                                }
                            }
                            RowLayout {
                                visible: row.connect && entry.command.length > 0
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent; spacing: 8
                                Rectangle {
                                    Layout.fillWidth: true; implicitHeight: 26; radius: 6
                                    color: Theme.inset; border.color: Theme.selection
                                    Text {
                                        objectName: "providerSettingCommand_" + entry.provider_name
                                        anchors.fill: parent; anchors.leftMargin: 8; anchors.rightMargin: 8
                                        text: entry.command; textFormat: Text.PlainText
                                        color: Theme.muted; font.family: Theme.monospaceFamily; font.pixelSize: 11
                                        elide: Text.ElideRight; verticalAlignment: Text.AlignVCenter
                                    }
                                }
                                ActionButton {
                                    objectName: "providerSettingCopy_" + entry.provider_name
                                    Layout.preferredWidth: panel.providerActionWidth
                                    text: "Copy"; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                    Accessible.name: "Copy sign-in command for " + entry.display_name
                                    onClicked: backend.copyText(entry.command)
                                }
                            }
                            ActionButton {
                                objectName: "providerSettingOpen_" + entry.provider_name
                                visible: row.connect && entry.url.length > 0
                                Layout.leftMargin: panel.providerIndent
                                text: "Open " + entry.site; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                Accessible.name: text
                                onClicked: Qt.openUrlExternally(entry.url)
                            }
                            Text {
                                objectName: "providerSettingConnect_" + entry.provider_name
                                visible: row.connect && entry.url.length === 0 && text.length > 0
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent
                                text: entry.connect_lines.join("\n"); textFormat: Text.PlainText
                                color: Theme.muted; font.pixelSize: 11; wrapMode: Text.WordWrap
                            }
                            Text {
                                objectName: "providerSettingNote_" + entry.provider_name
                                visible: row.toggle && text.length > 0
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent
                                text: [entry.error, entry.toggle_note].filter(line => line.length > 0).join("\n")
                                textFormat: Text.PlainText
                                color: entry.error.length > 0 ? Theme.orange : Theme.muted
                                font.pixelSize: 11; wrapMode: Text.WordWrap
                            }
                            Text {
                                objectName: "providerCliNote_" + entry.provider_name
                                visible: text.length > 0
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent
                                text: entry.cli_note || ""; textFormat: Text.PlainText
                                color: Theme.muted; font.pixelSize: 11; wrapMode: Text.WordWrap
                            }
                            RowLayout {
                                visible: (entry.cli_command || "").length > 0
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent; spacing: 8
                                Rectangle {
                                    Layout.fillWidth: true; implicitHeight: 26; radius: 6
                                    color: Theme.inset; border.color: Theme.selection
                                    Text {
                                        objectName: "providerCliCommand_" + entry.provider_name
                                        anchors.fill: parent; anchors.leftMargin: 8; anchors.rightMargin: 8
                                        text: entry.cli_command || ""; textFormat: Text.PlainText
                                        color: Theme.muted; font.family: Theme.monospaceFamily; font.pixelSize: 11
                                        elide: Text.ElideRight; verticalAlignment: Text.AlignVCenter
                                    }
                                }
                                ActionButton {
                                    objectName: "providerCliCopy_" + entry.provider_name
                                    Layout.preferredWidth: panel.providerActionWidth
                                    text: "Copy"; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                    Accessible.name: "Copy install command for " + entry.display_name
                                    onClicked: backend.copyText(entry.cli_command)
                                }
                            }
                            ActionButton {
                                objectName: "providerCliAction_" + entry.provider_name
                                visible: row.cliOffered && row.cliState === "idle" && !row.cliConsentOpen
                                Layout.leftMargin: panel.providerIndent
                                text: entry.cli_step === "install" ? "Install agy…" : "Update"
                                quiet: true; implicitHeight: 26; font.pixelSize: 11
                                Accessible.name: entry.cli_step === "install" ? "Install agy for " + entry.display_name
                                    : "Update agy for " + entry.display_name
                                onClicked: backend.requestProviderCliInstall(entry.id)
                            }
                            Rectangle {
                                objectName: "providerCliConsent_" + entry.provider_name
                                visible: row.cliConsentOpen
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent; Layout.topMargin: 4
                                implicitHeight: cliConsentBody.implicitHeight + 24
                                radius: 9; color: Theme.inset
                                ColumnLayout {
                                    id: cliConsentBody
                                    anchors { left: parent.left; right: parent.right; top: parent.top; margins: 12 }
                                    spacing: 8
                                    Text {
                                        objectName: "providerCliConsentText_" + entry.provider_name
                                        text: entry.cli_consent || ""; textFormat: Text.PlainText
                                        color: Theme.foreground; font.pixelSize: 12; lineHeight: 1.3
                                        Layout.fillWidth: true; wrapMode: Text.WordWrap
                                    }
                                    RowLayout {
                                        spacing: 8
                                        ActionButton {
                                            objectName: "providerCliConfirm_" + entry.provider_name
                                            text: entry.cli_step === "update" ? "Download update" : "Download and install"
                                            implicitHeight: 32; font.pixelSize: 12
                                            onClicked: backend.confirmProviderCliInstall()
                                        }
                                        ActionButton {
                                            objectName: "providerCliCancel_" + entry.provider_name
                                            text: "Cancel"; quiet: true; implicitHeight: 32; font.pixelSize: 12
                                            onClicked: backend.cancelProviderCliConsent()
                                        }
                                    }
                                }
                            }
                            ColumnLayout {
                                visible: row.cliState !== "idle"
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent; spacing: 4
                                Text {
                                    objectName: "providerCliStatus_" + entry.provider_name
                                    text: backend.providerCliInstall.status_text || ""; textFormat: Text.PlainText
                                    color: row.cliState === "failed" || row.cliState === "unconfirmed" ? Theme.orange : Theme.muted
                                    font.pixelSize: 11; Layout.fillWidth: true; wrapMode: Text.WordWrap
                                }
                                RowLayout {
                                    spacing: 4
                                    ActionButton {
                                        objectName: "providerCliStop_" + entry.provider_name
                                        visible: row.cliState === "running"
                                        text: "Cancel"; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                        Accessible.name: "Cancel the agy installation"
                                        onClicked: backend.cancelProviderCliInstall()
                                    }
                                    ActionButton {
                                        objectName: "providerCliDone_" + entry.provider_name
                                        visible: row.cliState === "succeeded"
                                        text: "Done"; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                        onClicked: backend.dismissProviderCliInstall()
                                    }
                                    ActionButton {
                                        objectName: "providerCliRetry_" + entry.provider_name
                                        visible: row.cliOffered && (row.cliState === "failed" || row.cliState === "cancelled" || row.cliState === "unconfirmed")
                                        text: "Try again"; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                        Accessible.name: "Try installing agy again"
                                        onClicked: backend.requestProviderCliInstall(entry.id)
                                    }
                                    ActionButton {
                                        objectName: "providerCliDismiss_" + entry.provider_name
                                        visible: row.cliState === "failed" || row.cliState === "cancelled" || row.cliState === "unconfirmed"
                                        text: "Dismiss"; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                        onClicked: backend.dismissProviderCliInstall()
                                    }
                                }
                            }
                            Rectangle {
                                objectName: "providerTerms_" + entry.provider_name
                                visible: row.termsOpen
                                Layout.fillWidth: true; Layout.leftMargin: panel.providerIndent; Layout.topMargin: 4
                                implicitHeight: termsBody.implicitHeight + 24
                                radius: 9; color: Theme.inset
                                ColumnLayout {
                                    id: termsBody
                                    anchors { left: parent.left; right: parent.right; top: parent.top; margins: 12 }
                                    spacing: 8
                                    Text {
                                        objectName: "providerTermsText_" + entry.provider_name
                                        text: entry.terms.text || ""; textFormat: Text.PlainText
                                        color: Theme.foreground; font.pixelSize: 12; lineHeight: 1.3
                                        Layout.fillWidth: true; wrapMode: Text.WordWrap
                                    }
                                    Flow {
                                        visible: termsLinks.count > 0
                                        Layout.fillWidth: true; Layout.preferredHeight: childrenRect.height; spacing: 4
                                        Repeater {
                                            id: termsLinks
                                            model: entry.terms.links || []
                                            // The directory keeps only https links without user info.
                                            ActionButton {
                                                required property var modelData
                                                required property int index
                                                objectName: "providerTermsLink_" + entry.provider_name + "_" + index
                                                text: "Open " + modelData.label; quiet: true; implicitHeight: 26; font.pixelSize: 11
                                                Accessible.name: text
                                                onClicked: Qt.openUrlExternally(modelData.url)
                                            }
                                        }
                                    }
                                    Check {
                                        objectName: "providerTermsAccept_" + entry.provider_name
                                        text: "I've read this and accept the risk"
                                        checked: row.termsOpen && panel.termsAccepted
                                        onClicked: panel.acceptedTermsId = checked ? entry.terms.id : ""
                                    }
                                    RowLayout {
                                        spacing: 8
                                        ActionButton {
                                            id: termsConfirm
                                            objectName: "providerTermsConfirm_" + entry.provider_name
                                            text: "Turn on"; implicitHeight: 32; font.pixelSize: 12
                                            enabled: row.termsOpen && panel.termsAccepted && entry.can_toggle
                                            Accessible.name: "Turn on " + entry.display_name
                                            // Until it can act it stays readable but doesn't light up under the pointer;
                                            // the shared disabled label is too faint on this button.
                                            hoverEnabled: enabled
                                            contentItem: Text {
                                                text: termsConfirm.text; font: termsConfirm.font
                                                color: termsConfirm.enabled ? Theme.foreground : Theme.muted
                                                horizontalAlignment: Text.AlignHCenter; verticalAlignment: Text.AlignVCenter
                                            }
                                            onClicked: {
                                                // The request names the notice that was acknowledged, never a newer one.
                                                const id = entry.id, accepted = panel.acceptedTermsId
                                                panel.termsProviderId = ""
                                                if (!backend.setProviderEnabled(id, true, accepted)) {
                                                    enabledCheck.forceActiveFocus()
                                                    return
                                                }
                                                // Refused before sending: keep the notice and its acknowledgement.
                                                panel.termsProviderId = id
                                                panel.acceptedTermsId = accepted
                                            }
                                        }
                                        ActionButton {
                                            objectName: "providerTermsCancel_" + entry.provider_name
                                            text: "Cancel"; quiet: true; implicitHeight: 32; font.pixelSize: 12
                                            onClicked: {
                                                panel.termsProviderId = ""
                                                enabledCheck.forceActiveFocus()
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
                ColumnLayout {
                    objectName: "providerSettingsMissingList"
                    visible: missingRows.count > 0
                    Layout.fillWidth: true; spacing: 6
                    Caption { text: "Hidden cards not reported by the server" }
                    Repeater {
                        id: missingRows
                        model: backend.hiddenWithoutRow
                        delegate: RowLayout {
                            required property var modelData
                            Layout.fillWidth: true; spacing: 8
                            Text {
                                text: modelData.display_name; textFormat: Text.PlainText
                                color: Theme.foreground; font.pixelSize: 12; font.weight: Font.Medium
                                Layout.fillWidth: true; elide: Text.ElideRight
                            }
                            Text {
                                text: panel.hideLabel(modelData.hide_mode)
                                color: Theme.muted; font.pixelSize: 11
                            }
                            ShowProviderButton {
                                objectName: "providerSettingShow_" + modelData.row_key
                                providerLabel: modelData.display_name
                                rowKey: modelData.row_key
                            }
                        }
                    }
                }
            }
            RowLayout {
                Layout.fillWidth: true
                ColumnLayout { Layout.fillWidth: true; spacing: 6
                    Caption { text: "Refresh interval" }
                    Text { text: "Fetch the latest backend readings"; color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true }
                }
                Choice {
                    id: interval; objectName: "refreshInterval"; model: panel.intervalValues.map(value => panel.intervalLabel(value))
                    Accessible.name: "Refresh interval"
                    onActivated: panel.selectedInterval = panel.intervalValues[currentIndex]
                }
            }
            RowLayout {
                Layout.fillWidth: true
                ColumnLayout { Layout.fillWidth: true; spacing: 6
                    Caption { text: "Usage meters" }
                    Text {
                        text: trayAvailable ? "Percentage shown on cards and in the tray" : "Percentage shown on cards"
                        color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true; wrapMode: Text.Wrap
                    }
                }
                Choice {
                    id: meterDisplay; objectName: "meterDisplay"; model: ["Used", "Remaining"]
                    Accessible.name: "Usage meters"
                }
            }
            RowLayout {
                Layout.fillWidth: true; visible: trayAvailable
                ColumnLayout { Layout.fillWidth: true; spacing: 6
                    Caption { text: "Tray icon" }
                    Text { text: "Provider shown in the tray meter"; color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true }
                }
                Choice {
                    id: trayProvider; objectName: "trayProvider"; model: ["First provider", "Nearest limit"]
                    Accessible.name: "Provider shown in the tray"
                }
            }
            Check { id: notifications; text: "Notify about usage, banked resets, and updates"; palette.windowText: Theme.foreground; font.pixelSize: 12 }
            Check {
                id: unusedReminders; objectName: "unusedReminders"; enabled: notifications.checked
                text: "Remind me about unused weekly allowance"; Accessible.name: text
            }
            Check { id: shareBrowser; objectName: "shareBrowserSignIns"; visible: Qt.platform.os === "windows"; text: "Share browser sign-ins with the server"; Accessible.name: text }
            Text {
                text: Qt.platform.os === "osx"
                      ? "Closing the window keeps Headroom in your menu bar.\nRight-click its icon to quit."
                      : "Closing the window keeps Headroom in your system tray.\nUse the tray menu to quit."
                color: Theme.muted; font.pixelSize: 12; lineHeight: 1.4; visible: trayAvailable
            }
            StartupSettings { Layout.fillWidth: true }
            AppInfoSettings { id: aboutUpdates; Layout.fillWidth: true }
            ActionButton { text: "Open diagnostics"; quiet: true; onClicked: { panel.close(); panel.diagnosticsRequested() } }
        }
    }
            Text { id: error; visible: text.length > 0; Layout.fillWidth: true; wrapMode: Text.WordWrap; color: Theme.red; font.pixelSize: 12 }
            RowLayout {
                Layout.fillWidth: true; Layout.topMargin: 6
                ActionButton { text: "Cancel"; quiet: true; onClicked: panel.close() }
                Item { Layout.fillWidth: true }
                ActionButton { objectName: "saveConnection"; text: "Save & connect  →"; accent: true; onClicked: panel.saveAndConnect() }
            }
    }
}
