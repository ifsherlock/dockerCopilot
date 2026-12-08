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

type richCell struct {
	html     string
	fallback string
}

type richField struct {
	label string
	value richCell
}

type notificationNote struct {
	icon  string
	label string
	text  string
}

type notificationDetails struct {
	sectionTitle string
	headers      []string
	rows         [][]richCell
	visible      int
	moreUnit     string
}

func richPlainCell(text string) richCell {
	escaped := escapeHTML(text)
	return richCell{html: escaped, fallback: escaped}
}

func richBoldCell(text string) richCell {
	formatted := "<b>" + escapeHTML(text) + "</b>"
	return richCell{html: formatted, fallback: formatted}
}

func richCodeCell(text string) richCell {
	formatted := "<code>" + escapeHTML(text) + "</code>"
	return richCell{html: formatted, fallback: formatted}
}

func richIconLabelCell(icon, text string) richCell {
	escaped := icon + " " + escapeHTML(text)
	return richCell{html: escaped, fallback: escaped}
}

func richIconBoldCell(icon, text string) richCell {
	formatted := icon + " <b>" + escapeHTML(text) + "</b>"
	return richCell{html: formatted, fallback: formatted}
}

func richIconCodeCell(icon, text string) richCell {
	formatted := icon + " <code>" + escapeHTML(text) + "</code>"
	return richCell{html: formatted, fallback: formatted}
}

func richTable(summary []richField, sectionTitle string, headers []string, rows [][]richCell) string {
	var b strings.Builder
	b.WriteString("<table bordered striped>")
	for _, field := range summary {
		writeRichTableRow(&b, []richCell{richPlainCell(field.label), field.value})
	}
	if sectionTitle != "" && len(rows) > 0 {
		// Span the shared columns so the section label does not affect their widths.
		fmt.Fprintf(&b, `<tr><th align="left" colspan="%d">%s</th></tr>`, len(headers), escapeHTML(sectionTitle))
	}
	if len(headers) > 0 {
		b.WriteString("<tr>")
		for _, header := range headers {
			b.WriteString(`<th align="left">` + escapeHTML(header) + "</th>")
		}
		b.WriteString("</tr>")
	}
	for _, row := range rows {
		writeRichTableRow(&b, row)
	}
	b.WriteString("</table>")
	return b.String()
}

func writeRichTableRow(b *strings.Builder, row []richCell) {
	b.WriteString("<tr>")
	for _, cell := range row {
		b.WriteString(`<td align="left">` + cell.html + "</td>")
	}
	b.WriteString("</tr>")
}

func formatNotificationNote(note notificationNote, maxLen int) string {
	text := note.text
	if maxLen > 0 {
		text = shorten(text, maxLen)
	}
	prefix := ""
	if note.icon != "" {
		prefix = note.icon + " "
	}
	if note.label != "" {
		return prefix + "<b>" + escapeHTML(note.label) + "：</b>" + escapeHTML(text)
	}
	return prefix + escapeHTML(text)
}

func renderNotification(title string, summary []richField, details notificationDetails, note notificationNote, footer string) notificationContent {
	const maxRichRows = 80
	var rich, fallback strings.Builder
	rich.WriteString(richPanelHeading(title))
	fallback.WriteString("<b>" + escapeHTML(title) + "</b>")
	end := min(len(details.rows), maxRichRows)
	visible := min(end, details.visible)
	if len(summary) > 0 || visible > 0 {
		headers := details.headers
		if visible == 0 {
			headers = nil
		}
		rich.WriteString(richTable(summary, details.sectionTitle, headers, details.rows[:visible]))
	}
	if len(summary) > 0 {
		fallback.WriteString("\n")
		for _, field := range summary {
			fallback.WriteString("\n" + escapeHTML(field.label) + "：" + field.value.fallback)
		}
	}
	if note.text != "" {
		rich.WriteString("<blockquote><p>" + formatNotificationNote(note, 0) + "</p></blockquote>")
		fallback.WriteString("\n\n" + formatNotificationNote(note, 240))
	}
	if len(details.rows) > 0 {
		if details.sectionTitle != "" {
			fallback.WriteString("\n\n<b>" + escapeHTML(details.sectionTitle) + "</b>")
		} else {
			fallback.WriteString("\n")
		}
		unit := firstNonEmpty(details.moreUnit, "条明细")
		if end > visible {
			fmt.Fprintf(&rich, "<details><summary>📂 展开其余 %d %s</summary>", end-visible, unit)
			rich.WriteString(richTable(nil, "", details.headers, details.rows[visible:end]))
			rich.WriteString("</details>")
		}
		if end < len(details.rows) {
			fmt.Fprintf(&rich, "<p><i>… 另有 %d %s未显示</i></p>", len(details.rows)-end, unit)
		}
		for _, row := range details.rows[:visible] {
			parts := make([]string, 0, len(row))
			for _, cell := range row {
				if cell.fallback != "" {
					parts = append(parts, cell.fallback)
				}
			}
			fallback.WriteString("\n• " + strings.Join(parts, " · "))
		}
		if visible < len(details.rows) {
			fmt.Fprintf(&fallback, "\n… 另有 %d %s", len(details.rows)-visible, unit)
		}
	}
	if footer != "" {
		rich.WriteString("<footer>" + escapeHTML(footer) + "</footer>")
		fallback.WriteString("\n\n<i>" + escapeHTML(footer) + "</i>")
	}
	return notificationContent{rich: rich.String(), fallback: fallback.String()}
}

func renderStartupNotification(instances []instanceConfig, proxy string, at time.Time) notificationContent {
	rows := make([][]richCell, 0, len(instances))
	for _, instance := range instances {
		name := shorten(instance.Name, 80)
		if instance.Local {
			rows = append(rows, []richCell{richIconBoldCell("🟢", name), richIconLabelCell("🏠", "本地实例")})
		} else {
			rows = append(rows, []richCell{richIconBoldCell("🔵", name), richIconLabelCell("🌐", "远端实例")})
		}
	}
	proxyCell := richIconBoldCell("🔗", "直连（未启用）")
	if trimmed := strings.TrimSpace(proxy); trimmed != "" && !strings.EqualFold(trimmed, "none") {
		proxyCell = richIconCodeCell("🛡️", shorten(trimmed, 128))
	}
	summary := []richField{
		{label: "🟢 运行状态", value: richBoldCell("已就绪")},
		{label: "🕒 启动时间", value: richCodeCell(at.Format(time.DateTime))},
		{label: "🖥 实例数量", value: richBoldCell(fmt.Sprintf("%d 个", len(instances)))},
		{label: "🌐 网络代理", value: proxyCell},
	}
	details := notificationDetails{
		sectionTitle: "📡 可用实例列表",
		headers:      []string{"🖥 实例名称", "⚡ 接入方式"},
		rows:         rows,
		visible:      8,
		moreUnit:     "个实例",
	}
	return renderNotification("🎉 Docker Copilot Bot 启动成功", summary, details, notificationNote{}, "💡 发送 /help 查看可用命令 · Bot 已准备就绪")
}

func renderUpdatesNotification(evt botnotify.UpdatesEvent, instance string) notificationContent {
	rows := make([][]richCell, 0, len(evt.Items))
	var runningCount, stoppedCount, pausedCount, restartingCount, createdCount int
	for _, item := range evt.Items {
		icon, stateLabel, isRunning := containerStateInfo(item.State)
		switch strings.ToLower(strings.TrimSpace(item.State)) {
		case "running":
			runningCount++
		case "exited", "stopped", "dead":
			stoppedCount++
		case "paused":
			pausedCount++
		case "restarting":
			restartingCount++
		case "created":
			createdCount++
		}
		name := shorten(item.Name, 80)
		nameCell := richIconBoldCell(icon, name)
		if stateLabel != "" && !isRunning {
			formatted := icon + " <b>" + escapeHTML(name) + "</b> · <i>" + escapeHTML(stateLabel) + "</i>"
			nameCell = richCell{html: formatted, fallback: formatted}
		}
		imageRef := oneLineImageRef(item.Image)
		imageCell := richCell{
			html:     "<code>" + escapeHTML(shorten(imageRef, 160)) + "</code>",
			fallback: "<code>" + escapeHTML(shorten(imageRef, 80)) + "</code>",
		}
		rows = append(rows, []richCell{nameCell, imageCell})
	}
	summary := []richField{
		{label: "🖥 目标实例", value: richBoldCell(shorten(instance, 100))},
		{label: "📦 新增可更新", value: richIconBoldCell("🔔", fmt.Sprintf("%d 个", len(evt.Items)))},
	}
	if dist := formatContainerStateDistribution(runningCount, stoppedCount, pausedCount, restartingCount, createdCount); dist != "" {
		summary = append(summary, richField{label: "📌 容器状态", value: richCell{html: dist, fallback: dist}})
	}
	details := notificationDetails{
		sectionTitle: "📋 待更新容器明细",
		headers:      []string{"📦 容器", "🏷 目标镜像"},
		rows:         rows,
		visible:      8,
		moreUnit:     "个容器",
	}
	return renderNotification("🆕 检测到可更新容器", summary, details, notificationNote{}, notificationTime("🕒 检测时间", evt.At))
}

func containerStateInfo(state string) (icon string, label string, running bool) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running":
		return "🟢", "运行中", true
	case "exited", "stopped", "dead":
		return "⚪", "已停止", false
	case "paused":
		return "⏸️", "已暂停", false
	case "restarting":
		return "🔄", "重启中", false
	case "created":
		return "🟡", "已创建", false
	default:
		return "📦", "", false
	}
}

func formatContainerStateDistribution(running, stopped, paused, restarting, created int) string {
	parts := make([]string, 0, 5)
	if running > 0 {
		parts = append(parts, fmt.Sprintf("🟢 运行中 <b>%d</b>", running))
	}
	if stopped > 0 {
		parts = append(parts, fmt.Sprintf("⚪ 已停止 <b>%d</b>", stopped))
	}
	if paused > 0 {
		parts = append(parts, fmt.Sprintf("⏸️ 已暂停 <b>%d</b>", paused))
	}
	if restarting > 0 {
		parts = append(parts, fmt.Sprintf("🔄 重启中 <b>%d</b>", restarting))
	}
	if created > 0 {
		parts = append(parts, fmt.Sprintf("🟡 已创建 <b>%d</b>", created))
	}
	return strings.Join(parts, " · ")
}

func automationOutcomeCell(okCount, failedCount int, emptyLabel string) richCell {
	switch {
	case failedCount == 0 && okCount > 0:
		return richIconBoldCell("✅", "全部成功")
	case failedCount > 0 && okCount > 0:
		return richIconBoldCell("⚠️", "部分失败")
	case failedCount > 0:
		return richIconBoldCell("❌", "全部失败")
	default:
		return richIconBoldCell("ℹ️", emptyLabel)
	}
}

func renderAutomationNotification(evt botnotify.AutomationEvent) notificationContent {
	if evt.Kind == botnotify.KindSelfUpdate {
		return renderSelfUpdateNotification(evt)
	}
	title := "🧹 自动清理镜像"
	statLabel := "📊 清理统计"
	sectionTitle := "📋 清理明细"
	emptyLabel := "无需清理"
	headers := []string{"🖼 镜像", "💾 释放空间 / 原因"}
	if evt.Kind == botnotify.KindUpdateContainers {
		title = "🆙 自动更新容器"
		statLabel = "📊 更新统计"
		sectionTitle = "📋 更新明细"
		emptyLabel = "无需更新"
		headers = []string{"📦 容器", "🏷 镜像 / 原因"}
	}
	footer := notificationTime("🕒 完成时间", evt.At)
	if evt.Err != "" {
		summary := []richField{
			{label: "📌 执行结果", value: richIconBoldCell("❌", "任务执行失败")},
		}
		note := notificationNote{icon: "⚠️", label: "错误原因", text: shorten(evt.Err, 320)}
		return renderNotification(title, summary, notificationDetails{}, note, footer)
	}
	statsHTML := fmt.Sprintf("✅ 成功 <b>%d</b> · ❌ 失败 <b>%d</b>", evt.OK, evt.Failed)
	summary := []richField{
		{label: "📌 执行结果", value: automationOutcomeCell(evt.OK, evt.Failed, emptyLabel)},
		{label: statLabel, value: richCell{html: statsHTML, fallback: statsHTML}},
	}
	var deletedSize int64
	rows := make([][]richCell, 0, len(evt.Items))
	for _, item := range evt.Items {
		name := shorten(item.Name, 80)
		var nameCell, detailCell richCell
		switch {
		case item.Err != "":
			nameCell = richIconBoldCell("❌", name)
			detailCell = richCell{
				html:     "⚠️ " + escapeHTML(shorten(item.Err, 200)),
				fallback: "⚠️ " + escapeHTML(shorten(item.Err, 100)),
			}
		case evt.Kind == botnotify.KindCleanImages:
			deletedSize += item.Size
			nameCell = richIconBoldCell("✅", name)
			detailCell = richIconBoldCell("💾", inventory.SizeFormat(item.Size))
		default:
			nameCell = richIconBoldCell("✅", name)
			imageRef := oneLineImageRef(item.Image)
			detailCell = richCell{
				html:     "<code>" + escapeHTML(shorten(imageRef, 160)) + "</code>",
				fallback: "<code>" + escapeHTML(shorten(imageRef, 80)) + "</code>",
			}
		}
		rows = append(rows, []richCell{nameCell, detailCell})
	}
	if evt.Kind == botnotify.KindCleanImages && evt.OK > 0 {
		summary = append(summary, richField{label: "💾 释放空间", value: richBoldCell(inventory.SizeFormat(deletedSize))})
	}
	var note notificationNote
	if evt.SkippedSelf {
		note = notificationNote{icon: "💡", label: "提示", text: "DockerCopilot 自身有更新，已自动跳过，请手动更新程序。"}
	}
	details := notificationDetails{
		sectionTitle: sectionTitle,
		headers:      headers,
		rows:         rows,
		visible:      10,
		moreUnit:     "条明细",
	}
	return renderNotification(title, summary, details, note, footer)
}

func renderSelfUpdateNotification(evt botnotify.AutomationEvent) notificationContent {
	statusCell := richIconBoldCell("✅", "更新成功")
	if evt.Failed > 0 || evt.Err != "" {
		statusCell = richIconBoldCell("❌", "更新失败")
	}
	summary := []richField{{label: "📌 更新状态", value: statusCell}}
	reason := evt.Err
	if len(evt.Items) > 0 {
		item := evt.Items[0]
		if item.Image != "" {
			imageRef := oneLineImageRef(item.Image)
			summary = append(summary, richField{
				label: "📦 目标镜像",
				value: richCell{
					html:     "<code>" + escapeHTML(shorten(imageRef, 180)) + "</code>",
					fallback: "<code>" + escapeHTML(shorten(imageRef, 100)) + "</code>",
				},
			})
		}
		if item.Err != "" {
			reason = item.Err
		}
	}
	var note notificationNote
	if reason != "" {
		note = notificationNote{icon: "⚠️", label: "失败原因", text: shorten(reason, 320)}
	}
	return renderNotification("🔄 DockerCopilot 自更新", summary, notificationDetails{}, note, notificationTime("🕒 完成时间", evt.At))
}

func notificationTime(label string, at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return label + " " + at.Format(time.DateTime)
}
