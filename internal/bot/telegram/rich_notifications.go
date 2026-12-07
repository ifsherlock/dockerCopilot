package telegram

import (
	"fmt"
	"strings"
	"time"

	"github.com/onlyLTY/dockerCopilot/internal/domain/botnotify"
	"github.com/onlyLTY/dockerCopilot/internal/domain/inventory"
)

type notificationContent struct {
	rich     string
	fallback string
}

func notificationTable(headers []string, rows [][]string) string {
	var b strings.Builder
	b.WriteString("<table bordered striped compact>")
	if len(headers) > 0 {
		b.WriteString("<tr>")
		for _, header := range headers {
			b.WriteString("<th>" + escapeHTML(header) + "</th>")
		}
		b.WriteString("</tr>")
	}
	for _, row := range rows {
		b.WriteString("<tr>")
		for _, cell := range row {
			b.WriteString("<td>" + escapeHTML(cell) + "</td>")
		}
		b.WriteString("</tr>")
	}
	b.WriteString("</table>")
	return b.String()
}

type notificationDetails struct {
	headers []string
	rows    [][]string
	visible int
}

func renderNotification(title string, summary [][]string, details notificationDetails, note, footer string) notificationContent {
	const maxRichRows = 80
	const maxFallbackLine = 120
	var rich, fallback strings.Builder
	heading := "<b>" + escapeHTML(title) + "</b>"
	rich.WriteString("<p>" + heading + "</p>")
	fallback.WriteString(heading)
	if len(summary) > 0 {
		rich.WriteString(notificationTable(nil, summary))
		fallback.WriteString("\n")
		for _, row := range summary {
			fallback.WriteString("\n" + escapeHTML(strings.Join(row, "：")))
		}
	}
	if note != "" {
		rich.WriteString("<blockquote><p>" + escapeHTML(note) + "</p></blockquote>")
		fallback.WriteString("\n\n" + escapeHTML(shorten(note, 240)))
	}
	if len(details.rows) > 0 {
		visible := min(len(details.rows), details.visible)
		rich.WriteString(notificationTable(details.headers, details.rows[:visible]))
		end := min(len(details.rows), maxRichRows)
		if end > visible {
			fmt.Fprintf(&rich, "<details><summary>展开其余 %d 条明细</summary>", end-visible)
			rich.WriteString(notificationTable(details.headers, details.rows[visible:end]))
			rich.WriteString("</details>")
		}
		if end < len(details.rows) {
			fmt.Fprintf(&rich, "<p>另有 %d 条未显示</p>", len(details.rows)-end)
		}
		fallback.WriteString("\n")
		for _, row := range details.rows[:visible] {
			fallback.WriteString("\n" + escapeHTML(shorten(strings.Join(row, " · "), maxFallbackLine)))
		}
		if visible < len(details.rows) {
			fmt.Fprintf(&fallback, "\n… 另有 %d 条", len(details.rows)-visible)
		}
	}
	if footer != "" {
		rich.WriteString("<footer>" + escapeHTML(footer) + "</footer>")
		fallback.WriteString("\n\n" + escapeHTML(footer))
	}
	return notificationContent{rich: rich.String(), fallback: fallback.String()}
}

func renderStartupNotification(instances []instanceConfig, proxy string, at time.Time) notificationContent {
	rows := make([][]string, 0, len(instances))
	for _, instance := range instances {
		rows = append(rows, []string{shorten(instance.Name, 100)})
	}
	summary := [][]string{
		{"启动时间", at.Format(time.DateTime)},
		{"实例数量", fmt.Sprintf("%d 个", len(instances))},
		{"代理", shorten(proxy, 128)},
	}
	details := notificationDetails{headers: []string{"可用实例"}, rows: rows, visible: 8}
	return renderNotification("🎉 Docker Copilot Bot 启动成功", summary, details, "", "发送 /help 查看可用命令")
}

func renderUpdatesNotification(evt botnotify.UpdatesEvent, instance string) notificationContent {
	rows := make([][]string, 0, len(evt.Items))
	for _, item := range evt.Items {
		name := shorten(item.Name, 100)
		if state := notificationContainerState(item.State); state != "" {
			name += " · " + state
		}
		rows = append(rows, []string{name, shorten(oneLineImageRef(item.Image), 180)})
	}
	summary := [][]string{{"实例", shorten(instance, 100)}, {"新增可更新", fmt.Sprintf("%d 个", len(evt.Items))}}
	details := notificationDetails{headers: []string{"容器", "镜像"}, rows: rows, visible: 8}
	return renderNotification("🆕 检测到可更新容器", summary, details, "", notificationTime("检测时间", evt.At))
}

func notificationContainerState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running":
		return "运行中"
	case "exited", "stopped", "dead":
		return "已停止"
	case "paused":
		return "已暂停"
	case "restarting":
		return "重启中"
	default:
		return ""
	}
}

func renderAutomationNotification(evt botnotify.AutomationEvent) notificationContent {
	if evt.Kind == botnotify.KindSelfUpdate {
		return renderSelfUpdateNotification(evt)
	}
	title := "🧹 自动清理镜像"
	headers := []string{"状态", "镜像", "大小 / 失败原因"}
	if evt.Kind == botnotify.KindUpdateContainers {
		title = "🆙 自动更新容器"
		headers = []string{"状态", "容器", "镜像 / 失败原因"}
	}
	footer := notificationTime("完成时间", evt.At)
	if evt.Err != "" {
		return renderNotification(title, nil, notificationDetails{}, "任务失败 · "+shorten(evt.Err, 320), footer)
	}
	summary := [][]string{{"✅ 成功", fmt.Sprint(evt.OK)}, {"❌ 失败", fmt.Sprint(evt.Failed)}}
	var deletedSize int64
	rows := make([][]string, 0, len(evt.Items))
	for _, item := range evt.Items {
		status, detail := "✅ 成功", item.Image
		switch {
		case item.Err != "":
			status, detail = "❌ 失败", item.Err
		case evt.Kind == botnotify.KindCleanImages:
			deletedSize += item.Size
			detail = inventory.SizeFormat(item.Size)
		}
		rows = append(rows, []string{status, shorten(item.Name, 100), shorten(detail, 220)})
	}
	if evt.Kind == botnotify.KindCleanImages && evt.OK > 0 {
		summary = append(summary, []string{"已删除镜像大小合计", inventory.SizeFormat(deletedSize)})
	}
	note := ""
	if evt.SkippedSelf {
		note = "DockerCopilot 自身有更新，请手动更新程序。"
	}
	details := notificationDetails{headers: headers, rows: rows, visible: 10}
	return renderNotification(title, summary, details, note, footer)
}

func renderSelfUpdateNotification(evt botnotify.AutomationEvent) notificationContent {
	status := "✅ 更新成功"
	if evt.Failed > 0 || evt.Err != "" {
		status = "❌ 更新失败"
	}
	summary := [][]string{{"状态", status}}
	reason := evt.Err
	if len(evt.Items) > 0 {
		item := evt.Items[0]
		if item.Image != "" {
			summary = append(summary, []string{"目标镜像", shorten(item.Image, 180)})
		}
		if item.Err != "" {
			reason = item.Err
		}
	}
	return renderNotification("🔄 DockerCopilot 自更新", summary, notificationDetails{}, shorten(reason, 320), notificationTime("完成时间", evt.At))
}

func notificationTime(label string, at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return label + " " + at.Format(time.DateTime)
}
