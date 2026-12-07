package telegram

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onlyLTY/dockerCopilot/internal/domain/botnotify"
	"github.com/onlyLTY/dockerCopilot/internal/domain/inventory"
)

func TestNotificationPreviewsMatchProductionLayouts(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)
	titles := []string{"启动成功", "检测到可更新容器", "自动清理镜像", "自动更新容器", "DockerCopilot 自更新"}
	previews := notificationPreviews(at)
	if len(previews) != len(titles) {
		t.Fatalf("got %d previews, want %d", len(previews), len(titles))
	}
	for i, title := range titles {
		t.Run(title, func(t *testing.T) {
			content := previews[i]
			for _, want := range []string{"试发示例", title, at.Format(time.DateTime)} {
				if !strings.Contains(content.rich, want) || !strings.Contains(content.fallback, want) {
					t.Errorf("field %q missing from preview", want)
				}
			}
			if !strings.Contains(content.rich, "<table bordered striped compact>") || strings.Contains(content.fallback, "<table") {
				t.Error("preview must provide both native table and regular HTML versions")
			}
		})
	}
}

func TestUpdatesNotificationFoldsOverflowAndEscapesValues(t *testing.T) {
	items := make([]botnotify.UpdatableItem, 81)
	for i := range items {
		items[i] = botnotify.UpdatableItem{Name: fmt.Sprintf("<web&%02d>", i), Image: "nginx:latest", State: "running"}
	}
	content := renderUpdatesNotification(botnotify.UpdatesEvent{Items: items}, "<local>")
	for _, want := range []string{"&lt;local&gt;", "&lt;web&amp;00&gt; · 运行中", "<details><summary>展开其余 72 条明细</summary>", "另有 1 条未显示"} {
		if !strings.Contains(content.rich, want) {
			t.Errorf("rich layout is missing %q", want)
		}
	}
	if strings.Contains(content.rich, "<web") || strings.Contains(content.fallback, "<web") {
		t.Error("container name must be escaped in both layouts")
	}
	if strings.Contains(content.fallback, "web&amp;08") || !strings.Contains(content.fallback, "另有 73 条") {
		t.Error("fallback should show only the first eight containers and the remaining count")
	}
}

func TestAutomationNotificationCleanupSizeAndSelfUpdateError(t *testing.T) {
	cleanup := renderAutomationNotification(botnotify.AutomationEvent{
		Kind: botnotify.KindCleanImages, OK: 1, Failed: 1,
		Items: []botnotify.AutomationItem{
			{Name: "deleted", Size: 5 << 20},
			{Name: "retained", Size: 40 << 20, Err: "<image is in use>"},
		},
	})
	if !strings.Contains(cleanup.rich, "已删除镜像大小合计</td><td>"+inventory.SizeFormat(5<<20)) || !strings.Contains(cleanup.rich, "&lt;image is in use&gt;") {
		t.Fatalf("cleanup notification has incorrect total or error: %s", cleanup.rich)
	}
	self := renderAutomationNotification(botnotify.AutomationEvent{
		Kind: botnotify.KindSelfUpdate, Failed: 1, Err: "旧版失败摘要",
		Items: []botnotify.AutomationItem{{Image: "app:latest", Err: "镜像拉取失败"}},
	})
	for _, want := range []string{"更新失败", "app:latest", "镜像拉取失败"} {
		if !strings.Contains(self.rich, want) || !strings.Contains(self.fallback, want) {
			t.Errorf("self-update failure is missing %q", want)
		}
	}
}
