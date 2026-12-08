package telegram

import (
	"encoding/xml"
	"fmt"
	"io"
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
			if !strings.Contains(content.rich, "<table bordered striped>") || strings.Contains(content.rich, "compact>") || strings.Contains(content.fallback, "<table") {
				t.Errorf("preview must use spacious native table and regular HTML fallback: %s", content.rich)
			}
			if !strings.Contains(content.rich, "<h3>") || !strings.Contains(content.rich, "<footer>") {
				t.Errorf("preview missing heading or footer: %s", content.rich)
			}
		})
	}
	if !strings.Contains(previews[0].rich, "🏠 本地实例") || !strings.Contains(previews[0].rich, "🌐 远端实例") {
		t.Errorf("startup preview should distinguish local and remote instances: %s", previews[0].rich)
	}
	for _, emoji := range []string{"🟢", "⚪", "⏸️", "📂"} {
		if !strings.Contains(previews[1].rich, emoji) {
			t.Errorf("updates preview missing status emoji %q: %s", emoji, previews[1].rich)
		}
	}
}

func TestUpdatesNotificationFoldsOverflowAndEscapesValues(t *testing.T) {
	items := make([]botnotify.UpdatableItem, 81)
	for i := range items {
		state := "running"
		if i == 1 {
			state = "exited"
		}
		items[i] = botnotify.UpdatableItem{Name: fmt.Sprintf("<web&%02d>", i), Image: "nginx:latest", State: state}
	}
	content := renderUpdatesNotification(botnotify.UpdatesEvent{Items: items}, "<local>")
	for _, want := range []string{
		"<h3>🆕 检测到可更新容器</h3>",
		"<b>&lt;local&gt;</b>",
		"🟢 运行中 <b>80</b> · ⚪ 已停止 <b>1</b>",
		`<tr><th align="left" colspan="2">📋 待更新容器明细</th></tr>`,
		"🟢 <b>&lt;web&amp;00&gt;</b>",
		"⚪ <b>&lt;web&amp;01&gt;</b> · <i>已停止</i>",
		"<code>nginx:latest</code>",
		"<details><summary>📂 展开其余 72 个容器</summary>",
		"另有 1 个容器未显示",
	} {
		if !strings.Contains(content.rich, want) {
			t.Errorf("rich layout is missing %q\ngot: %s", want, content.rich)
		}
	}
	mainTable, _, _ := strings.Cut(content.rich, "<details>")
	if strings.Count(mainTable, "<table") != 1 || !strings.Contains(mainTable, `<th align="left">📦 容器</th>`) {
		t.Errorf("summary and visible details must share one table with left-aligned headers: %s", mainTable)
	}
	if strings.Contains(content.rich, "<web") || strings.Contains(content.fallback, "<web") {
		t.Error("container name must be escaped in both layouts")
	}
	if strings.Contains(content.fallback, "web&amp;08") || !strings.Contains(content.fallback, "另有 73 个容器") {
		t.Errorf("fallback should show only the first eight containers and the remaining count: %s", content.fallback)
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
	for _, want := range []string{
		"⚠️ <b>部分失败</b>",
		`<td align="left">💾 释放空间</td><td align="left"><b>` + inventory.SizeFormat(5<<20) + "</b></td>",
		"✅ <b>deleted</b>",
		"❌ <b>retained</b>",
		"⚠️ &lt;image is in use&gt;",
		`<tr><th align="left" colspan="2">📋 清理明细</th></tr>`,
	} {
		if !strings.Contains(cleanup.rich, want) {
			t.Fatalf("cleanup notification missing %q: %s", want, cleanup.rich)
		}
	}
	self := renderAutomationNotification(botnotify.AutomationEvent{
		Kind: botnotify.KindSelfUpdate, Failed: 1, Err: "旧版失败摘要",
		Items: []botnotify.AutomationItem{{Image: "app:latest", Err: "镜像拉取失败"}},
	})
	for _, want := range []string{"❌ <b>更新失败</b>", "<code>app:latest</code>", "镜像拉取失败"} {
		if !strings.Contains(self.rich, want) || !strings.Contains(self.fallback, want) {
			t.Errorf("self-update failure is missing %q\nrich: %s\nfallback: %s", want, self.rich, self.fallback)
		}
	}
}

func assertValidTelegramRichHTML(t *testing.T, name, markup string) {
	t.Helper()
	allowed := map[string]bool{
		"h3": true, "p": true, "hr": true, "b": true, "i": true, "code": true, "pre": true,
		"blockquote": true, "table": true, "tr": true, "th": true, "td": true,
		"details": true, "summary": true, "footer": true,
		"tg-button-row": true, "tg-button": true,
	}
	normalized := strings.NewReplacer(
		"<table bordered striped>", `<table bordered="1" striped="1">`,
		"<hr>", "<hr/>",
	).Replace(markup)
	dec := xml.NewDecoder(strings.NewReader("<root>" + normalized + "</root>"))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("%s produced invalid rich HTML: %v\nmarkup: %s", name, err, markup)
		}
		if start, ok := tok.(xml.StartElement); ok && start.Name.Local != "root" {
			if !allowed[start.Name.Local] {
				t.Fatalf("%s used unsupported rich HTML tag <%s>\nmarkup: %s", name, start.Name.Local, markup)
			}
			if start.Name.Local == "th" || start.Name.Local == "td" {
				left := false
				for _, attr := range start.Attr {
					left = left || (attr.Name.Local == "align" && attr.Value == "left")
				}
				if !left {
					t.Fatalf("%s contains a cell without left alignment: %s", name, markup)
				}
			}
		}
	}
}

func TestAllRenderedRichHTMLIsWellFormed(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)
	for i, preview := range notificationPreviews(at) {
		assertValidTelegramRichHTML(t, fmt.Sprintf("preview[%d]", i), preview.rich)
	}
	assertValidTelegramRichHTML(t, "automation-error", renderAutomationNotification(botnotify.AutomationEvent{
		Kind: botnotify.KindUpdateContainers, Err: "docker <daemon> timeout & retry", At: at,
	}).rich)
	assertValidTelegramRichHTML(t, "status-panel", renderStatusPanel("NAS<&>", 5, 3, 2, 7, 1).richHTML)
	assertValidTelegramRichHTML(t, "container-detail", renderContainerDetailPanel(containerView{
		Name: "<web>", Status: "running", UsingImage: "nginx:alpine", ID: "abc123", HaveUpdate: true,
	}, "NAS").richHTML)
	assertValidTelegramRichHTML(t, "version-panel", renderVersionPanel("NAS", "2.1.41", "2026-12-07", "2.1.42", "有新版本").richHTML)
	assertValidTelegramRichHTML(t, "task-progress", renderTaskProgressPanel("更新", "NAS", progressSnapshot{
		TaskID: "t-1", Percentage: 50, Message: "拉取中", Name: "web", Logs: []string{"line <1>"},
	}).richHTML)
	assertValidTelegramRichHTML(t, "task-notice", renderTaskProgressNotice("⏳", "更新", "NAS", "t-1", "等待中", "detail").richHTML)
	assertValidTelegramRichHTML(t, "batch-progress", renderBatchProgressPanel("批量更新", "NAS",
		[]batchTask{{Name: "web", TaskID: "t-1"}, {Name: "db", TaskID: "t-2"}},
		map[string]progressSnapshot{"t-1": {Percentage: 100, Message: "完成", IsDone: true}},
		[]string{"cache"}, false,
	).richHTML)
	session := updateSession{ID: "sess", InstanceName: "NAS", Items: []containerView{{ID: "abcdef1234567890", Name: "web", UsingImage: "nginx:alpine", Status: "running"}}}
	updatesPanel, _ := renderUpdatesSession(session, 0)
	assertValidTelegramRichHTML(t, "updates-session", updatesPanel.withPrefix("⏳ 缓存结果").richHTML)
}
