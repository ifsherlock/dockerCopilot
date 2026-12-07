package telegram

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onlyLTY/dockerCopilot/internal/svc"
	"github.com/zeromicro/go-zero/core/logx"
)

type progressSnapshot struct {
	TaskID     string
	Percentage int
	Message    string
	Name       string
	DetailMsg  string
	IsDone     bool
	Logs       []string
}

func (r *Runtime) startTaskProgressWatcher(ctx context.Context, chatID int64, instance instanceConfig, title string, taskID string) {
	if taskID == "" {
		return
	}
	panel := renderTaskProgressNotice("⏳", title, instance.Name, taskID, "正在获取任务进度...", "")
	if messageID := r.showTelegramPanel(ctx, chatID, 0, panel, nil); messageID > 0 {
		go r.watchTaskProgress(ctx, chatID, messageID, instance, title, taskID)
	}
}

func (r *Runtime) watchTaskProgress(ctx context.Context, chatID int64, messageID int, instance instanceConfig, title string, taskID string) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	var lastPanel telegramPanel
	for i := 0; i < 120; i++ {
		snapshot, err := r.fetchTaskProgress(ctx, instance, taskID)
		var panel telegramPanel
		if err != nil {
			panel = renderTaskProgressNotice("⚠️", title, instance.Name, taskID, "获取进度失败", shorten(err.Error(), 160))
		} else {
			panel = renderTaskProgressPanel(title, instance.Name, snapshot)
		}
		if panel != lastPanel && r.editProgressPanel(ctx, chatID, messageID, panel) {
			lastPanel = panel
		}
		if err == nil && snapshot.IsDone {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	panel := renderTaskProgressNotice("⏱", title, instance.Name, taskID, "进度轮询超时，请稍后手动检查。", "")
	r.editProgressPanel(ctx, chatID, messageID, panel)
}

func (r *Runtime) fetchTaskProgress(ctx context.Context, instance instanceConfig, taskID string) (progressSnapshot, error) {
	if instance.Local {
		progress, ok := r.svcCtx.GetProgress(taskID)
		if !ok {
			return progressSnapshot{}, fmt.Errorf("taskID 未找到")
		}
		return progressSnapshot{
			TaskID: taskID, Percentage: progress.Percentage, Message: progress.Message, Name: progress.Name,
			DetailMsg: progress.DetailMsg, IsDone: progress.IsDone, Logs: progress.Logs,
		}, nil
	}
	data, err := newRemoteClient(instance).progress(ctx, taskID)
	if err != nil {
		return progressSnapshot{}, err
	}
	return progressSnapshot{
		TaskID:     svc.AsString(data["taskID"], taskID),
		Percentage: svc.AsInt(data["percentage"], 0),
		Message:    svc.AsString(data["message"], svc.AsString(data["msg"], "")),
		Name:       svc.AsString(data["name"], ""),
		DetailMsg:  svc.AsString(data["detailMsg"], ""),
		IsDone:     svc.AsBool(data["isDone"]),
		Logs:       svc.StringList(data["logs"]),
	}, nil
}

func renderProgressBarCell(percentage int) richCell {
	pct := percentage
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	const slots = 8
	filled := (pct*slots + 50) / 100
	if filled > slots {
		filled = slots
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", slots-filled)
	formatted := fmt.Sprintf("<code>%s</code> <b>%d%%</b>", bar, pct)
	return richCell{html: formatted, fallback: formatted}
}

func renderTaskProgressPanel(title string, instanceName string, snapshot progressSnapshot) telegramPanel {
	icon, stateLabel := "⏳", "进行中"
	switch {
	case snapshot.IsDone && isProgressFailed(snapshot):
		icon, stateLabel = "❌", "执行失败"
	case snapshot.IsDone:
		icon, stateLabel = "✅", "已完成"
		if snapshot.Percentage < 100 {
			snapshot.Percentage = 100
		}
	}
	message := firstNonEmpty(snapshot.Message, "执行中")
	fields := []richField{
		{label: "🖥 目标实例", value: richBoldCell(instanceName)},
		{label: "🆔 TaskID", value: richCodeCell(snapshot.TaskID)},
		{label: "📊 执行进度", value: renderProgressBarCell(snapshot.Percentage)},
		{label: "📌 当前状态", value: richIconLabelCell(icon, message)},
	}
	if snapshot.Name != "" {
		fields = append(fields, richField{label: "📦 目标对象", value: richCodeCell(snapshot.Name)})
	}
	panel := renderKeyValuePanel(fmt.Sprintf("%s %s · %s", icon, title, stateLabel), fields, "")
	detail := strings.TrimSpace(snapshot.DetailMsg)
	if detail == "" && len(snapshot.Logs) > 0 {
		detail = strings.Join(snapshot.Logs, "\n")
	}
	if detail != "" {
		escapedDetail := escapeHTML(shorten(detail, 1200))
		panel.richHTML += "<hr><p><b>📝 执行详情</b></p><pre>" + escapedDetail + "</pre>"
		panel.fallbackHTML += "\n\n📝 <b>执行详情</b>\n<code>" + escapedDetail + "</code>"
	}
	return panel
}

func renderTaskProgressNotice(icon, title, instanceName, taskID, status, detail string) telegramPanel {
	fields := []richField{
		{label: "🖥 目标实例", value: richBoldCell(instanceName)},
		{label: "🆔 TaskID", value: richCodeCell(taskID)},
		{label: "📌 当前状态", value: richIconLabelCell(icon, status)},
	}
	if detail != "" {
		fields = append(fields, richField{label: "📝 详细信息", value: richCodeCell(detail)})
	}
	return renderKeyValuePanel(fmt.Sprintf("%s %s", icon, title), fields, "")
}

func (r *Runtime) editProgressPanel(ctx context.Context, chatID int64, messageID int, panel telegramPanel) bool {
	if err := r.editTelegramPanel(ctx, chatID, messageID, panel, nil); err != nil {
		logx.Errorf("更新 Telegram 进度失败 chat=%d message=%d: %v", chatID, messageID, err)
		return false
	}
	return true
}

// batchTask 描述批量更新面板中的一个任务。
type batchTask struct {
	Name   string
	TaskID string
}

// startBatchProgressWatcher 用一条聚合消息展示一批任务的进度，
// 定期原地编辑刷新，替代“每个容器一条进度消息”的刷屏模式。
// failedSubmit 是提交阶段就失败的容器名，直接以失败状态列出。
func (r *Runtime) startBatchProgressWatcher(ctx context.Context, chatID int64, instance instanceConfig, title string, tasks []batchTask, failedSubmit []string) {
	if len(tasks) == 0 && len(failedSubmit) == 0 {
		return
	}
	panel := renderBatchProgressPanel(title, instance.Name, tasks, nil, failedSubmit, false)
	messageID := r.showTelegramPanel(ctx, chatID, 0, panel, nil)
	if messageID > 0 && len(tasks) > 0 {
		go r.watchBatchProgress(ctx, chatID, messageID, instance, title, tasks, failedSubmit, panel)
	}
}

func (r *Runtime) watchBatchProgress(ctx context.Context, chatID int64, messageID int, instance instanceConfig, title string, tasks []batchTask, failedSubmit []string, lastPanel telegramPanel) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	snapshots := map[string]progressSnapshot{}
	for i := 0; i < 240; i++ {
		allDone := true
		for _, task := range tasks {
			if snap, ok := snapshots[task.TaskID]; ok && snap.IsDone {
				continue
			}
			snap, err := r.fetchTaskProgress(ctx, instance, task.TaskID)
			if err == nil {
				snapshots[task.TaskID] = snap
			}
			if snap, ok := snapshots[task.TaskID]; !ok || !snap.IsDone {
				allDone = false
			}
		}
		panel := renderBatchProgressPanel(title, instance.Name, tasks, snapshots, failedSubmit, allDone)
		if panel != lastPanel && r.editProgressPanel(ctx, chatID, messageID, panel) {
			lastPanel = panel
		}
		if allDone {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	panel := renderBatchProgressPanel(title, instance.Name, tasks, snapshots, failedSubmit, false)
	const notice = "进度轮询超时，未完成的任务请稍后手动检查。"
	panel.richHTML += "<blockquote><p>⏱ <b>提示：</b>" + notice + "</p></blockquote>"
	panel.fallbackHTML += "\n\n⏱ <b>提示：</b>" + notice
	r.editProgressPanel(ctx, chatID, messageID, panel)
}

func renderBatchProgressPanel(title string, instanceName string, tasks []batchTask, snapshots map[string]progressSnapshot, failedSubmit []string, allDone bool) telegramPanel {
	done, okCount, failCount := 0, 0, len(failedSubmit)
	for _, task := range tasks {
		if snap, ok := snapshots[task.TaskID]; ok && snap.IsDone {
			done++
			if isProgressFailed(snap) {
				failCount++
			} else {
				okCount++
			}
		}
	}
	head := "⏳"
	if allDone {
		switch {
		case failCount == 0:
			head = "✅"
		case okCount > 0:
			head = "⚠️"
		default:
			head = "❌"
		}
	}
	progressSummary := fmt.Sprintf("<b>%d / %d</b> 已完成", done, len(tasks))
	if failCount > 0 {
		progressSummary += fmt.Sprintf(" · ❌ 失败 <b>%d</b>", failCount)
	}
	summary := []richField{
		{label: "🖥 目标实例", value: richBoldCell(instanceName)},
		{label: "📊 执行进度", value: richCell{html: progressSummary, fallback: progressSummary}},
	}
	var fallback strings.Builder
	fmt.Fprintf(&fallback, "<b>%s %s</b>\n\n🖥 目标实例：<b>%s</b>\n📊 执行进度：%s\n", head, escapeHTML(title), escapeHTML(instanceName), progressSummary)
	rows := make([][]richCell, 0, len(tasks)+len(failedSubmit))
	for _, task := range tasks {
		snap, ok := snapshots[task.TaskID]
		var statusCell richCell
		switch {
		case !ok:
			statusCell = richIconLabelCell("⏳", "等待进度…")
		case snap.IsDone && isProgressFailed(snap):
			statusCell = richIconBoldCell("❌", shorten(firstNonEmpty(snap.Message, "失败"), 60))
		case snap.IsDone:
			statusCell = richIconBoldCell("✅", shorten(firstNonEmpty(snap.Message, "完成"), 60))
		default:
			formatted := fmt.Sprintf("⏳ <code>%d%%</code> %s", snap.Percentage, escapeHTML(shorten(firstNonEmpty(snap.Message, "执行中"), 48)))
			statusCell = richCell{html: formatted, fallback: formatted}
		}
		fmt.Fprintf(&fallback, "\n• <b>%s</b> · %s", escapeHTML(task.Name), statusCell.fallback)
		rows = append(rows, []richCell{richBoldCell(task.Name), statusCell})
	}
	for _, name := range failedSubmit {
		failCell := richIconBoldCell("❌", "提交失败")
		fmt.Fprintf(&fallback, "\n• <b>%s</b> · %s", escapeHTML(name), failCell.fallback)
		rows = append(rows, []richCell{richBoldCell(name), failCell})
	}
	var rich strings.Builder
	rich.WriteString(richPanelHeading(fmt.Sprintf("%s %s", head, title)))
	rich.WriteString(richKeyValueTable(summary))
	if len(rows) > 0 {
		rich.WriteString("<hr><p><b>📋 任务明细</b></p>")
		rich.WriteString(richTable([]string{"📦 容器", "📌 状态"}, rows))
	}
	return telegramPanel{
		richHTML:     rich.String(),
		fallbackHTML: fallback.String(),
	}
}

// isProgressFailed 依据任务文案粗略判断结束状态是否为失败。
func isProgressFailed(snapshot progressSnapshot) bool {
	msg := snapshot.Message + " " + snapshot.DetailMsg
	return strings.Contains(msg, "失败") || strings.Contains(strings.ToLower(msg), "error") || strings.Contains(msg, "异常")
}
