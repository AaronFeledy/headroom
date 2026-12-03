import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ColumnLayout {
    id: meter
    objectName: "meter_" + providerName + "_" + bucket.id
    required property var bucket
    required property string providerName
    property bool compact: false
    // A stale meter keeps the last successful reading and frozen pace muted.
    property bool stale: false
    property var retainedPace: null
    property var notificationViewport: null
    property bool presentingNotifications: false
    property color accent: Theme.purple
    property var concern: { meter.clock; return backend.concern(providerName, bucket) }
    property bool warning: concern.severity > 0
    property color usageColor: concern.color || Theme.purple
    property var clock: backend.state
    property var pace: {
        meter.clock
        if (meter.stale) return meter.retainedPace || ({available: false, label: "Pace unavailable", detail: ""})
        return backend.pacing(providerName, bucket)
    }
    property bool statusOnly: !backend.isPercent(bucket)
    readonly property bool remaining: backend.settings.showRemaining
    // Where a used or elapsed percentage sits on the bar.
    function barPercent(value) { return meter.remaining ? 100 - value : value }
    // One choice for every meter and the tray.
    function switchDisplay() { backend.setShowRemaining(!meter.remaining) }
    // The card's drag area owns the mouse, so it asks whether a click hit the percentage.
    function valueContains(source, x, y) { return usageValue.visible && usageValue.contains(usageValue.mapFromItem(source, x, y)) }
    function detailOf(source) { return (meter.remaining ? source.remainingDetail : source.detail) || "" }
    readonly property string providerDetails: bucket.detail_text || ""
    readonly property string usageDetails: (meter.stale
        ? "Shown from the last successful reading. Pacing is the last known estimate and stays frozen until a fresh reading arrives."
            + (detailOf(pace) ? "\n\nLast known pacing:\n" + detailOf(pace) : "")
        : detailOf(concern)) + (providerDetails ? "\n\n" + providerDetails : "")
    readonly property string billingDetails: {
        meter.clock
        const reset = backend.resetTimeLabel(bucket.resets_at || "")
        return [providerDetails, reset ? "Resets: " + reset : ""].filter(line => line.length > 0).join("\n\n")
    }
    spacing: 6
    GridLayout {
        id: meterHeader
        Layout.fillWidth: true
        // A full-width meter can share one line; smaller grid cells retain two.
        readonly property bool inlineValue: meter.compact && width >= titleLabel.implicitWidth
            + (severityLabel.visible ? severityLabel.implicitWidth + 8 : 0)
            + usageValue.implicitWidth + columnSpacing
        columns: inlineValue ? 2 : 1
        columnSpacing: 12; rowSpacing: 6
        RowLayout {
            Layout.fillWidth: true; spacing: 8
            Text {
                id: titleLabel
                objectName: "meterLabel_" + meter.providerName + "_" + meter.bucket.id
                textFormat: Text.PlainText; text: meter.bucket.label
                color: Theme.foreground; font.pixelSize: 13
                Layout.fillWidth: true; Layout.maximumWidth: Math.ceil(implicitWidth)
                elide: Text.ElideRight
                HoverHandler { id: titleHover }
                MeterToolTip {
                    visible: titleHover.hovered && meter.billingDetails.length > 0
                    text: meter.billingDetails
                }
            }
            Text {
                id: severityLabel
                objectName: "meterSeverity_" + meter.providerName + "_" + meter.bucket.id
                visible: meter.warning && !meter.statusOnly && !meter.stale
                text: meter.concern.level || ""
                color: meter.usageColor; font.pixelSize: 10; font.weight: Font.Medium
            }
            Item { Layout.fillWidth: true }
        }
        RowLayout {
            id: usageValue
            visible: !meter.statusOnly
            Layout.alignment: meterHeader.inlineValue ? Qt.AlignRight : Qt.AlignLeft
            spacing: 5
            objectName: "meterValue_" + meter.providerName + "_" + meter.bucket.id
            readonly property string switchText: meter.remaining ? "Show percent used" : "Show percent left"
            activeFocusOnTab: true
            Accessible.role: Accessible.Button
            Accessible.name: percentLabel.text + " " + unitLabel.text + ", " + backend.displayName(meter.providerName) + " " + meter.bucket.label
            Accessible.description: switchText
            Accessible.onPressAction: meter.switchDisplay()
            Keys.onPressed: function(event) {
                if ([Qt.Key_Return, Qt.Key_Enter, Qt.Key_Space].indexOf(event.key) < 0) return
                event.accepted = true
                if (!event.isAutoRepeat) meter.switchDisplay()
            }
            HoverHandler { id: valueHover; cursorShape: Qt.PointingHandCursor }
            ToolTip.visible: valueHover.hovered || activeFocus
            ToolTip.text: switchText
            ToolTip.delay: 500
            Text { id: percentLabel; objectName: "meterPercent_" + meter.providerName + "_" + meter.bucket.id; text: Math.max(0, meter.barPercent(Math.round(meter.bucket.utilization))) + "%"; color: meter.stale ? Theme.muted : meter.warning ? meter.usageColor : Theme.foreground; font.pixelSize: meter.compact ? 20 : 24; font.weight: Font.Medium; font.letterSpacing: -0.7 }
            Text { id: unitLabel; objectName: "meterUnit_" + meter.providerName + "_" + meter.bucket.id; text: meter.remaining ? "left" : "used"; font.underline: valueHover.hovered || usageValue.activeFocus; color: Theme.muted; font.pixelSize: 11; Layout.alignment: Qt.AlignBottom; Layout.bottomMargin: 4 }
        }
    }
    Item {
        id: graph
        property string notchLabel: ""
        objectName: "usageGraph_" + meter.providerName + "_" + meter.bucket.id
        visible: !meter.statusOnly
        Layout.fillWidth: true; implicitHeight: 12
        Accessible.role: Accessible.ProgressBar
        Accessible.name: backend.displayName(meter.providerName) + " " + meter.bucket.label
        Accessible.description: meter.usageDetails
        Rectangle {
            id: track
            objectName: "meterTrack_" + meter.providerName + "_" + meter.bucket.id
            anchors.verticalCenter: parent.verticalCenter
            width: parent.width; height: 6; radius: 3; color: Theme.selection
            Rectangle {
                objectName: "meterFill_" + meter.providerName + "_" + meter.bucket.id
                width: Math.max(0, parent.width * meter.barPercent(meter.bucket.utilization) / 100)
                height: parent.height; radius: 3
                color: meter.stale ? Theme.comment : meter.usageColor
                Behavior on width { objectName: "meterFillBehavior_" + meter.providerName + "_" + meter.bucket.id; enabled: !captureMode && !Theme.reducedMotion; NumberAnimation { duration: 350; easing.type: Easing.OutCubic } }
            }
            Repeater {
                objectName: "meterNotches_" + meter.providerName + "_" + meter.bucket.id
                model: backend.notches(meter.providerName, meter.bucket)
                Item {
                    required property var modelData
                    required property int index
                    objectName: "meterNotch_" + meter.providerName + "_" + meter.bucket.id + "_" + index
                    x: meter.barPercent(modelData.fraction * 100) / 100 * track.width - width / 2
                    width: 12; height: 12; y: -3
                    Rectangle { anchors.centerIn: parent; width: 1; height: 6; color: Theme.foreground; opacity: notchHover.hovered ? 0.9 : 0.30 }
                    HoverHandler {
                        id: notchHover
                        onHoveredChanged: {
                            if (hovered) graph.notchLabel = modelData.label
                            else if (graph.notchLabel === modelData.label) graph.notchLabel = ""
                        }
                    }
                    Component.onDestruction: if (graph.notchLabel === modelData.label) graph.notchLabel = ""
                }
            }
        }
        Rectangle {
            objectName: "paceMarker_" + meter.providerName + "_" + meter.bucket.id
            visible: meter.pace.available
            x: Math.max(0, Math.min(parent.width - width, parent.width * meter.barPercent(meter.pace.expected || 0) / 100 - width / 2))
            width: 4; height: 12; radius: 1
            color: meter.stale ? Theme.comment : Theme.foreground; border.width: 1; border.color: Theme.background
        }
        NotificationHighlight {
            objectName: "notificationHighlight_" + meter.objectName
            targetKey: meter.objectName
            viewport: meter.notificationViewport
            presenting: meter.presentingNotifications
        }
        HoverHandler { id: graphHover }
        MeterToolTip {
            visible: graphHover.hovered
            text: graph.notchLabel || meter.usageDetails
        }
    }
    GridLayout {
        id: meterFooter
        Layout.fillWidth: true
        // Keep countdowns or status beside pace when the complete footer fits.
        readonly property bool inlineReset: !meter.statusOnly && (resetLabel.visible || statusLabel.visible)
            && width >= Math.ceil(paceLabel.implicitWidth) + Math.ceil(resetDetails.implicitWidth) + columnSpacing
        columns: inlineReset ? 2 : 1
        columnSpacing: 12; rowSpacing: 5
        Text {
            id: paceLabel
            objectName: "paceLabel_" + meter.providerName + "_" + meter.bucket.id
            visible: !meter.statusOnly
            text: meter.pace.label
            Layout.fillWidth: true; elide: Text.ElideRight
            color: meter.stale || !meter.pace.available ? Theme.muted : meter.warning ? meter.usageColor
                : meter.pace.onPace ? Theme.muted : meter.pace.over ? Theme.orange : Theme.cyan
            font.pixelSize: 11
            HoverHandler { id: paceHover }
            ToolTip.visible: paceHover.hovered
            ToolTip.text: meter.stale ? meter.usageDetails : meter.detailOf(meter.concern)
        }
        RowLayout {
            id: resetDetails
            objectName: "meterResetDetails_" + meter.providerName + "_" + meter.bucket.id
            Layout.fillWidth: !meterFooter.inlineReset
            Layout.alignment: Qt.AlignRight | Qt.AlignVCenter
            spacing: 8
            Text {
                id: resetLabel
                objectName: "meterReset_" + meter.providerName + "_" + meter.bucket.id
                visible: !meter.bucket.status_text || !meter.bucket.status_text.trim()
                text: {
                    meter.clock
                    if (!meter.stale) return backend.countdown(meter.bucket.resets_at || "")
                    // Historical reading: name the scheduled time without implying the allowance has refilled.
                    const when = backend.resetTimeLabel(meter.bucket.resets_at || "")
                    if (!when) return "No scheduled reset"
                    return (new Date(meter.bucket.resets_at).getTime() > Date.now() ? "Resets " : "Reset was due ") + when
                }
                color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true; elide: Text.ElideRight
                HoverHandler { id: resetHover }
                MeterToolTip {
                    visible: resetHover.hovered && meter.billingDetails.length > 0
                    text: meter.billingDetails
                }
            }
            Text {
                id: statusLabel
                visible: !!meter.bucket.status_text && !!meter.bucket.status_text.trim()
                objectName: "meterStatus_" + meter.providerName + "_" + meter.bucket.id
                textFormat: Text.PlainText
                text: meter.bucket.status_text || ""
                Accessible.description: meter.billingDetails
                HoverHandler { id: statusHover }
                MeterToolTip {
                    objectName: "meterBillingTooltip_" + meter.providerName + "_" + meter.bucket.id
                    visible: statusHover.hovered && meter.billingDetails.length > 0
                    text: meter.billingDetails
                }
                color: Theme.muted; font.pixelSize: 11; Layout.fillWidth: true; wrapMode: Text.WordWrap
            }
        }
    }
}
