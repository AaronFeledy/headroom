import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ColumnLayout {
    id: details
    required property var provider
    property var clock
    property bool expanded: false
    property bool suppressPrepaidSummary: false
    readonly property var rows: { details.clock; return backend.detailRows(provider) }
    readonly property var summary: {
        details.clock
        const list = backend.detailSummary(provider)
        if (!details.suppressPrepaidSummary) return list
        return list.filter(line => !line.startsWith("Prepaid balance: ") && !line.startsWith("Previously reported: Prepaid balance: "))
    }
    objectName: "usageDetails_" + provider.provider_name
    readonly property var trends: provider.is_success && !provider.stale
        ? (provider.buckets || []).filter(b => b.history && backend.isPercent(b)) : []
    visible: rows.length > 0 || summary.length > 0 || trends.length > 0
    spacing: 6
    Repeater {
        model: details.summary
        TextEdit {
            required property string modelData
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            text: modelData
            textFormat: TextEdit.PlainText
            readOnly: true
            selectByMouse: true
            wrapMode: TextEdit.Wrap
            color: Theme.muted
            font.pixelSize: 12
            Accessible.role: Accessible.StaticText
            Accessible.name: text
        }
    }
    ActionButton {
        objectName: "usageDetailsToggle_" + details.provider.provider_name
        visible: details.rows.length > 0 || details.trends.length > 0
        quiet: true
        checkable: true
        checked: details.expanded
        text: checked ? "Hide details" : "Show details"
        implicitHeight: 30
        padding: 6
        font.pixelSize: 12
        Layout.alignment: Qt.AlignLeft
        Accessible.name: text
        Accessible.description: "Read-only usage information"
        onClicked: details.expanded = checked
    }
    Repeater {
        model: details.expanded ? details.trends : []
        UsageChart {
            required property var modelData
            bucket: modelData
            providerName: details.provider.provider_name
            Layout.fillWidth: true
            Layout.minimumWidth: 0
        }
    }
    Repeater {
        model: details.expanded ? details.rows : []
        TextEdit {
            required property string modelData
            required property int index
            objectName: "usageDetail_" + details.provider.provider_name + "_" + index
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            text: modelData
            textFormat: TextEdit.PlainText
            readOnly: true
            selectByMouse: true
            wrapMode: TextEdit.Wrap
            color: Theme.muted
            font.pixelSize: 11
            Accessible.role: Accessible.StaticText
            Accessible.name: text
        }
    }
}
