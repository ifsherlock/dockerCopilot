package telegram

import (
	"context"
	"fmt"
	"time"

	"github.com/onlyLTY/dockerCopilot/internal/domain/botnotify"
	"github.com/zeromicro/go-zero/core/logx"
)

func (r *Runtime) sendNotificationPreviews(ctx context.Context, chatID int64) {
	ctx = r.richContext(ctx)
	for _, content := range notificationPreviews(time.Now()) {
		if err := sendRichNotification(ctx, r.bot, chatID, content.rich, content.fallback, nil); err != nil {
			logx.Errorf("试发 Telegram 通知失败 chat=%d: %v", chatID, err)
			r.replyText(ctx, chatID, "❌ 通知试发中断，请查看 DockerCopilot 日志。")
			return
		}
	}
}

func notificationPreviews(at time.Time) []notificationContent {
	const instance = "demo"
	updates := botnotify.UpdatesEvent{Instance: instance, At: at}
	for i := 1; i <= 10; i++ {
		state := "running"
		switch i {
		case 2:
			state = "exited"
		case 3:
			state = "paused"
		}
		updates.Items = append(updates.Items, botnotify.UpdatableItem{
			Name: fmt.Sprintf("demo-web-%02d", i), Image: "nginx:alpine", State: state,
		})
	}
	cleanup := botnotify.AutomationEvent{
		Kind: botnotify.KindCleanImages, OK: 1, Failed: 1, At: at,
		Items: []botnotify.AutomationItem{
			{Name: "demo-app:v1", Size: 48 << 20},
			{Name: "demo-worker:v1", Err: "镜像仍被容器引用"},
		},
	}
	update := botnotify.AutomationEvent{
		Kind: botnotify.KindUpdateContainers, OK: 1, Failed: 1, SkippedSelf: true, At: at,
		Items: []botnotify.AutomationItem{
			{Name: "demo-web", Image: "nginx:alpine"},
			{Name: "demo-worker", Err: "拉取镜像超时"},
		},
	}
	self := botnotify.AutomationEvent{
		Kind: botnotify.KindSelfUpdate, OK: 1, At: at,
		Items: []botnotify.AutomationItem{{Image: "onlylty/dockercopilot:latest"}},
	}
	previews := []notificationContent{
		renderStartupNotification([]instanceConfig{{Name: instance, Local: true}, {Name: "demo-backup"}}, "none", at),
		renderUpdatesNotification(updates, instance),
		renderAutomationNotification(cleanup),
		renderAutomationNotification(update),
		renderAutomationNotification(self),
	}
	for i := range previews {
		previews[i].rich = "<p>🧪 <i>试发示例 · 仅预览通知排版</i></p><hr>" + previews[i].rich
		previews[i].fallback = "🧪 <i>试发示例 · 仅预览通知排版</i>\n\n" + previews[i].fallback
	}
	return previews
}
