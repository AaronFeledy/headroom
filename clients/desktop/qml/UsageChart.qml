import QtQuick
import QtQuick.Layouts

ColumnLayout {
    id: chart
    required property var bucket
    required property string providerName
    readonly property var history: bucket.history
    readonly property string forecast: history.run_out_at
        ? "Estimated limit " + backend.resetTimeLabel(new Date(history.run_out_at * 1000).toISOString()) : ""
    objectName: "usageChart_" + providerName + "_" + bucket.id
    spacing: 4
    RowLayout {
        Layout.fillWidth: true
        Text {
            text: chart.bucket.label + " · " + Math.round(100 - chart.bucket.utilization) + "% left"
            textFormat: Text.PlainText
            Layout.fillWidth: true
            elide: Text.ElideRight
            color: Theme.foreground
            font.pixelSize: 12
            font.weight: Font.Medium
        }
        Text {
            text: "Even pace"
            font.pixelSize: 11
            color: Theme.muted
            leftPadding: 22
            Row {
                spacing: 3
                anchors.verticalCenter: parent.verticalCenter
                Repeater {
                    model: 3
                    Rectangle { width: 4; height: 1; color: Theme.muted }
                }
            }
        }
    }
    Rectangle {
        Layout.fillWidth: true
        implicitHeight: 80
        color: Theme.inset
        radius: 6
        Canvas {
            id: plot
            anchors.fill: parent
            anchors.margins: 7
            Accessible.role: Accessible.Graphic
            Accessible.name: chart.bucket.label + " remaining allowance over this window. " + chart.forecast
            onWidthChanged: requestPaint()
            Connections { target: chart; function onHistoryChanged() { plot.requestPaint() } }
            onPaint: {
                const ctx = getContext("2d")
                ctx.clearRect(0, 0, width, height)
                const h = chart.history
                const x = at => 2 + (width - 4) * (at - h.start) / (h.end - h.start)
                const y = used => 2 + (height - 4) * used / 100
                ctx.lineWidth = 1
                ctx.strokeStyle = Theme.selection
                ctx.beginPath()
                ctx.moveTo(0, y(50))
                ctx.lineTo(width, y(50))
                ctx.stroke()
                ctx.setLineDash([4, 4])
                ctx.strokeStyle = Theme.muted
                ctx.beginPath()
                ctx.moveTo(x(h.start), y(0))
                ctx.lineTo(x(h.end), y(100))
                ctx.stroke()
                const points = h.points
                const last = points[points.length - 1]
                if (h.run_out_at) {
                    ctx.strokeStyle = Theme.orange
                    ctx.beginPath()
                    ctx.moveTo(x(last[0]), y(last[1]))
                    ctx.lineTo(x(h.run_out_at), y(100))
                    ctx.stroke()
                }
                ctx.setLineDash([])
                ctx.lineWidth = 2
                ctx.strokeStyle = Theme.cyan
                ctx.beginPath()
                ctx.moveTo(x(points[0][0]), y(points[0][1]))
                for (let i = 1; i < points.length; ++i)
                    ctx.lineTo(x(points[i][0]), y(points[i][1]))
                ctx.stroke()
                ctx.fillStyle = Theme.cyan
                ctx.beginPath()
                ctx.arc(x(last[0]), y(last[1]), 2.5, 0, 2 * Math.PI)
                ctx.fill()
            }
        }
    }
    RowLayout {
        Layout.fillWidth: true
        Text { text: "Start"; font.pixelSize: 11; color: Theme.muted }
        Text {
            Layout.fillWidth: true
            horizontalAlignment: Text.AlignHCenter
            text: chart.forecast
            objectName: chart.objectName + "_forecast"
            color: Theme.orange
            font.pixelSize: 11
            wrapMode: Text.Wrap
        }
        Text { text: "Reset"; font.pixelSize: 11; color: Theme.muted }
    }
}
