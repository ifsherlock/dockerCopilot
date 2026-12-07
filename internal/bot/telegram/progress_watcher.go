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

func renderTaskProgressPanel(title string, instanceName string, snapshot progressSnapshot) telegramPanel {
	status := "⏳ 进行中"
	if snapshot.IsDone {
		status = "✅ 已完成"
		if snapshot.Percentage < 100 {
			snapshot.Percentage = 100
		}
	}
	heading := fmt.Sprintf("%s <b>%s</b>", status, escapeHTML(title))
	message := firstNonEmpty(snapshot.Message, "执行中")
	fields := [][]string{
		{"实例", instanceName}, {"TaskID", snapshot.TaskID}, {"进度", fmt.Sprintf("%d%%", snapshot.Percentage)}, {"状态", message},
	}
	text := fmt.Sprintf("%s\n实例: <b>%s</b>\nTaskID: <code>%s</code>\n进度: <b>%s</b>\n状态: %s",
		heading, escapeHTML(instanceName), escapeHTML(snapshot.TaskID), fields[2][1], escapeHTML(message))
	if snapshot.Name != "" {
		fields = append(fields, []string{"目标", snapshot.Name})
		text += fmt.Sprintf("\n目标: <code>%s</code>", escapeHTML(snapshot.Name))
	}
	richHTML := richPanelFields(heading, fields)
	detail := strings.TrimSpace(snapshot.DetailMsg)
	if detail == "" && len(snapshot.Logs) > 0 {
		detail = strings.Join(snapshot.Logs, "\n")
	}
	if detail != "" {
		detail = escapeHTML(shorten(detail, 1200))
		text += "\n\n详情:\n<code>" + detail + "</code>"
		richHTML += "<p>详情</p><pre>" + detail + "</pre>"
	}
	return telegramPanel{richHTML: richHTML, fallbackHTML: text}
}

func renderTaskProgressNotice(icon, title, instanceName, taskID, status, detail string) telegramPanel {
	heading := fmt.Sprintf("%s <b>%s</b>", icon, escapeHTML(title))
	fields := [][]string{{"实例", instanceName}, {"TaskID", taskID}, {"状态", status}}
	text := fmt.Sprintf("%s\n实例: <b>%s</b>\nTaskID: <code>%s</code>\n\n%s", heading, escapeHTML(instanceName), escapeHTML(taskID), status)
	if detail != "" {
		fields = append(fields, []string{"详情", detail})
		text += ": <code>" + escapeHTML(detail) + "</code>"
	}
	return telegramPanel{richHTML: richPanelFields(heading, fields), fallbackHTML: text}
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
	const notice = "⏱ 进度轮询超时，未完成的任务请稍后手动检查。"
	panel.richHTML += richPanelParagraphs(notice)
	panel.fallbackHTML += "\n\n" + notice
	r.editProgressPanel(ctx, chatID, messageID, panel)
}

func renderBatchProgressPanel(title string, instanceName string, tasks []batchTask, snapshots map[string]progressSnapshot, failedSubmit []string, allDone bool) telegramPanel {
	done := 0
	for _, task := range tasks {
		if snap, ok := snapshots[task.TaskID]; ok && snap.IsDone {
			done++
		}
	}
	head := "⏳"
	if allDone {
		head = "✅"
	}
	var b strings.Builder
	heading := fmt.Sprintf("%s <b>%s</b>（%d/%d 完成）\n实例: <b>%s</b>\n", head, escapeHTML(title), done, len(tasks), escapeHTML(instanceName))
	b.WriteString(heading)
	rows := make([][]string, 0, len(tasks)+len(failedSubmit))
	for _, task := range tasks {
		snap, ok := snapshots[task.TaskID]
		var icon, status string
		switch {
		case !ok:
			icon, status = "⏳", "等待进度…"
		case snap.IsDone && isProgressFailed(snap):
			icon, status = "❌", shorten(firstNonEmpty(snap.Message, "失败"), 60)
		case snap.IsDone:
			icon, status = "✅", shorten(firstNonEmpty(snap.Message, "完成"), 60)
		default:
			icon = "⏳"
			status = fmt.Sprintf("%d%% %s", snap.Percentage, shorten(firstNonEmpty(snap.Message, "执行中"), 48))
		}
		fmt.Fprintf(&b, "\n%s <b>%s</b> %s", icon, escapeHTML(task.Name), escapeHTML(status))
		rows = append(rows, []string{task.Name, icon + " " + status})
	}
	for _, name := range failedSubmit {
		fmt.Fprintf(&b, "\n❌ <b>%s</b> 提交失败", escapeHTML(name))
		rows = append(rows, []string{name, "❌ 提交失败"})
	}
	return telegramPanel{
		richHTML:     richPanelParagraphs(heading) + notificationTable([]string{"容器", "状态"}, rows),
		fallbackHTML: b.String(),
	}
}

// isProgressFailed 依据任务文案粗略判断结束状态是否为失败。
func isProgressFailed(snapshot progressSnapshot) bool {
	msg := snapshot.Message + " " + snapshot.DetailMsg
	return strings.Contains(msg, "失败") || strings.Contains(strings.ToLower(msg), "error") || strings.Contains(msg, "异常")
}
