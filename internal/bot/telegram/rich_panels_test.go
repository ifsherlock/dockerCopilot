package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mymmrac/telego"
	ta "github.com/mymmrac/telego/telegoapi"
)

func TestRichUpdatesSessionPageKeepsCallbacks(t *testing.T) {
	r := &Runtime{}
	items := make([]containerView, 9)
	items[0] = containerView{Name: "first", UsingImage: "first:latest"}
	items[8] = containerView{Name: "last<&", UsingImage: "last:latest"}
	_, first := r.renderUpdatesPage(12, items, "NAS<&", 0)
	var next updateSessionCallback
	for _, data := range collectCallbackData(first) {
		if cb, ok := parseUpdateSessionCallback(data); ok && cb.Action == "page" {
			next = cb
		}
	}
	session, err := r.ensureUpdateSessions().get(12, next.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	panel, second := renderUpdatesSession(session, next.Index)
	for _, fragment := range []string{"<table bordered striped>", "<h3>🆙 可更新容器列表</h3>", `<th align="left" colspan="2">📋 本页容器明细</th>`, "NAS&lt;&amp;", "last&lt;&amp;", "<code>last:latest</code>", "第 2/2 页"} {
		if !strings.Contains(panel.richHTML, fragment) {
			t.Errorf("rich page missing %q: %s", fragment, panel.richHTML)
		}
	}
	if strings.Contains(panel.richHTML, "compact>") {
		t.Errorf("rich page should avoid cramped compact table: %s", panel.richHTML)
	}
	if strings.Contains(panel.richHTML, "first:latest") || strings.Contains(panel.fallbackHTML, "<table") {
		t.Fatalf("incorrect rendered page: %+v", panel)
	}
	for _, data := range []string{updateSessionCallbackData(session.ID, "item", 8), updateSessionPageCallbackData(session.ID, 0)} {
		if !containsString(collectCallbackData(second), data) {
			t.Errorf("second page has no callback %q", data)
		}
	}
}

func TestRichListPanelsKeepPaginationAndActions(t *testing.T) {
	images := make([]imageView, 9)
	images[0] = imageView{Name: "first-image"}
	images[8] = imageView{Name: "registry.test/team/demo<&", Tag: "v2", Size: "193 MB", UsageState: "running"}
	containers := make([]containerView, 9)
	containers[0] = containerView{Name: "first-container"}
	containers[8] = containerView{Name: "app<&", ID: "selected", Status: "Up 20 minutes", UsingImage: "demo:v2", HaveUpdate: true}
	backups := make([]string, 9)
	backups[0] = "first-backup.json"
	backups[8] = "backup<&.json"

	imagePanel := renderImagesPage(images, "NAS<&", 1)
	containerPanel := renderContainersPage(containers, "NAS<&", "selected", 1)
	for _, tc := range []struct {
		title     string
		detail    string
		panel     telegramPanel
		callbacks []string
	}{
		{"镜像", "registry.test/team/demo&lt;&amp;:v2", imagePanel,
			[]string{"images_page:0", "image:1:8", "images_page:1", "image_cleanup_menu:1", "cancel:"}},
		{"容器", "app&lt;&amp;", containerPanel,
			[]string{"containers_page:0", "containers_pick:1:8", "containers_page:1", "containers_close:"}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			assertValidTelegramRichHTML(t, tc.title, tc.panel.richHTML)
			for _, want := range []string{tc.title, "NAS&lt;&amp;", "第 2/2 页"} {
				if !strings.Contains(tc.panel.richHTML, want) || !strings.Contains(tc.panel.fallbackHTML, want) {
					t.Errorf("missing page information %q", want)
				}
			}
			if strings.Count(tc.panel.richHTML, tc.detail) != 1 ||
				strings.Contains(tc.panel.richHTML, "first-") || strings.Contains(tc.panel.richHTML, "<table") {
				t.Fatalf("items should appear only once, as buttons on this page: %s", tc.panel.richHTML)
			}
			got := collectCallbackData(tc.panel.fallbackMarkup)
			for _, want := range tc.callbacks {
				if !containsString(got, want) || !strings.Contains(tc.panel.richHTML, `data="`+want+`"`) {
					t.Errorf("page is missing callback %q: %v", want, got)
				}
			}
		})
	}
	backupPanel, backupMarkup := renderBackupsPage(backups, "NAS<&", 1)
	assertValidTelegramRichHTML(t, "backups", backupPanel.richHTML)
	if !strings.Contains(backupPanel.richHTML, "backup&lt;&amp;.json") ||
		!containsString(collectCallbackData(backupMarkup), "backup_detail:backup<&.json") {
		t.Fatal("backup list is missing the second page item")
	}
}

func TestSelectableListUsesKeyboardOnlyOnFallback(t *testing.T) {
	const sent = `{"ok":true,"result":{"message_id":27}}`
	const edited = `{"ok":true,"result":true}`
	const unsupported = `{"ok":false,"error_code":404,"description":"Not Found: method not found"}`
	const missingText = `{"ok":false,"error_code":400,"description":"Bad Request: text is required"}`
	r := newPanelTestRuntime(t, []expectedPanelRequest{
		{method: "sendRichMessage", rich: true, status: 200, response: sent, noKeyboard: true},
		{method: "editMessageText", messageID: 27, rich: true, status: 200, response: edited, callback: "back_images:0"},
		{method: "editMessageText", messageID: 27, rich: true, status: 200, response: edited, noKeyboard: true},
		{method: "sendRichMessage", rich: true, status: 404, response: unsupported, noKeyboard: true},
		{method: "sendMessage", status: 200, response: sent, callback: "image:0:0"},
		{method: "editMessageText", messageID: 27, rich: true, status: 400, response: missingText, noKeyboard: true},
		{method: "editMessageText", messageID: 27, status: 200, response: edited, callback: "image:0:0"},
	})
	ctx := context.Background()
	list := renderImagesPage([]imageView{{Name: "demo-image"}}, "NAS", 0)
	detail := renderKeyValuePanel("镜像详情", []richField{{label: "镜像", value: richCodeCell("demo-image")}}, "")
	back := &telego.InlineKeyboardMarkup{
		InlineKeyboard: [][]telego.InlineKeyboardButton{{{Text: "返回", CallbackData: "back_images:0"}}},
	}
	for _, id := range []int{
		r.showTelegramPanel(ctx, 12, 0, list, nil),
		r.showTelegramPanel(ctx, 12, 27, detail, back),
		r.showTelegramPanel(ctx, 12, 27, list, nil),
		r.showTelegramPanel(ctx, 12, 0, list, nil),
		r.showTelegramPanel(ctx, 12, 27, list, nil),
	} {
		if id != 27 {
			t.Fatalf("panel ID = %d, want 27", id)
		}
	}
}

type panelTestRoundTripper func(*http.Request) (*http.Response, error)

func (f panelTestRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type expectedPanelRequest struct {
	method     string
	messageID  int
	rich       bool
	status     int
	response   string
	callback   string
	noKeyboard bool
}

func newPanelTestRuntime(t *testing.T, expected []expectedPanelRequest) *Runtime {
	t.Helper()
	index := 0
	t.Cleanup(func() {
		if index != len(expected) {
			t.Errorf("made %d Telegram API calls, want %d", index, len(expected))
		}
	})
	caller := &ta.HTTPCaller{Client: &http.Client{Transport: panelTestRoundTripper(func(req *http.Request) (*http.Response, error) {
		method := req.URL.Path[strings.LastIndexByte(req.URL.Path, '/')+1:]
		if index >= len(expected) {
			t.Errorf("unexpected Telegram method %s", method)
			return nil, fmt.Errorf("unexpected Telegram method %s", method)
		}
		want := expected[index]
		index++
		var request struct {
			MessageID int                          `json:"message_id"`
			Rich      json.RawMessage              `json:"rich_message"`
			Markup    *telego.InlineKeyboardMarkup `json:"reply_markup"`
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if method != want.method || request.MessageID != want.messageID || (len(request.Rich) != 0) != want.rich {
			t.Errorf("call %d = %s, message %d, rich %v; want %+v", index, method, request.MessageID, len(request.Rich) != 0, want)
		}
		if want.callback != "" && !containsString(collectCallbackData(request.Markup), want.callback) {
			t.Errorf("call %d missing callback %q", index, want.callback)
		}
		if want.noKeyboard && request.Markup != nil && len(request.Markup.InlineKeyboard) != 0 {
			t.Errorf("call %d unexpectedly duplicated rich controls with an inline keyboard", index)
		}
		if method == "editMessageReplyMarkup" && (request.Markup == nil || request.Markup.InlineKeyboard == nil || len(request.Markup.InlineKeyboard) > 0) {
			t.Errorf("call %d must explicitly clear the replaced panel's keyboard", index)
		}
		return &http.Response{StatusCode: want.status, Body: io.NopCloser(strings.NewReader(want.response))}, nil
	})}}
	bot, err := telego.NewBot("123456:abcdefghijklmnopqrstuvwxyzABCDEFGHI", telego.WithAPICaller(caller))
	if err != nil {
		t.Fatal(err)
	}
	return &Runtime{bot: bot, apiCaller: caller, renderer: newTelegramRenderer(telego.ModeHTML, false)}
}

func TestTelegramPanelOldAPIThenNativeLifecycle(t *testing.T) {
	const sent = `{"ok":true,"result":{"message_id":27}}`
	const edited = `{"ok":true,"result":true}`
	r := newPanelTestRuntime(t, []expectedPanelRequest{
		{method: "sendRichMessage", rich: true, status: 404, response: `{"ok":false,"error_code":404,"description":"Not Found: method not found"}`, callback: "home_menu:"},
		{method: "sendMessage", status: 200, response: sent, callback: "home_menu:"},
		{method: "editMessageText", messageID: 27, rich: true, status: 400, response: `{"ok":false,"error_code":400,"description":"Bad Request: message text is empty"}`, callback: "home_menu:"},
		{method: "editMessageText", messageID: 27, status: 200, response: edited, callback: "home_menu:"},
		{method: "editMessageText", messageID: 27, rich: true, status: 200, response: edited, callback: "home_menu:"},
		{method: "editMessageText", messageID: 27, status: 200, response: edited},
	})
	ctx := context.Background()
	panel := renderStatusPanel("NAS", 5, 3, 2, 7, 1)
	messageID := r.showTelegramPanel(ctx, 12, 0, panel, homeOnlyMarkup())
	if messageID != 27 {
		t.Fatalf("fallback send message ID = %d, want 27", messageID)
	}
	for range 2 {
		if got := r.showTelegramPanel(ctx, 12, messageID, panel, homeOnlyMarkup()); got != messageID {
			t.Fatalf("edit message ID = %d, want %d", got, messageID)
		}
	}
	if got := r.showTelegramPanel(ctx, 12, messageID, telegramPanel{fallbackHTML: "home"}, nil); got != messageID {
		t.Fatalf("return to plain panel ID = %d, want %d", got, messageID)
	}
}

func TestTelegramPanelNavigationReplacesOnlyRejectedEdit(t *testing.T) {
	const rejected = `{"ok":false,"error_code":400,"description":"Bad Request: message can't be edited"}`
	const replaced = `{"ok":true,"result":{"message_id":28}}`
	const edited = `{"ok":true,"result":true}`
	r := newPanelTestRuntime(t, []expectedPanelRequest{
		{method: "editMessageText", messageID: 27, rich: true, status: 400, response: rejected},
		{method: "editMessageText", messageID: 27, status: 400, response: rejected},
		{method: "sendRichMessage", rich: true, status: 200, response: replaced, callback: "home_menu:"},
		{method: "editMessageReplyMarkup", messageID: 27, status: 200, response: edited},
		{method: "editMessageText", messageID: 28, rich: true, status: 200, response: edited},
	})
	panel := renderStatusPanel("NAS", 5, 3, 2, 7, 1)
	messageID := r.showTelegramPanel(context.Background(), 12, 27, panel, homeOnlyMarkup())
	if messageID != 28 {
		t.Fatalf("new message ID = %d, want 28", messageID)
	}
	r.showTelegramPanel(context.Background(), 12, messageID, panel, homeOnlyMarkup())
}

func TestTelegramProgressEditNeverSendsReplacement(t *testing.T) {
	const rejected = `{"ok":false,"error_code":400,"description":"Bad Request: message can't be edited"}`
	const edited = `{"ok":true,"result":true}`
	r := newPanelTestRuntime(t, []expectedPanelRequest{
		{method: "editMessageText", messageID: 27, rich: true, status: 400, response: rejected},
		{method: "editMessageText", messageID: 27, status: 400, response: rejected},
		{method: "editMessageText", messageID: 27, rich: true, status: 502, response: "Bad Gateway"},
		{method: "editMessageText", messageID: 27, rich: true, status: 200, response: edited},
	})
	panel := renderTaskProgressPanel("更新", "NAS", progressSnapshot{TaskID: "task-1", Percentage: 67, Logs: []string{"<tag>"}})
	for _, want := range []string{"67%", "<pre>&lt;tag&gt;</pre>", "<table bordered striped>", "<hr><p><b>📝 执行详情</b></p>"} {
		if !strings.Contains(panel.richHTML, want) {
			t.Fatalf("progress table missing %q: %s", want, panel.richHTML)
		}
	}
	for _, want := range []bool{false, false, true} {
		if got := r.editProgressPanel(context.Background(), 12, 27, panel); got != want {
			t.Fatalf("edit success = %v, want %v", got, want)
		}
	}
}

func TestRichPanelsStatusContainerVersionAndFailedProgress(t *testing.T) {
	status := renderStatusPanel("NAS", 5, 3, 2, 7, 1)
	for _, want := range []string{"<h3>📊 系统状态 · NAS</h3>", "<table bordered striped>", "📦 容器总数", "🔔 <b>2 个</b>", "🟡 <b>1 个</b>"} {
		if !strings.Contains(status.richHTML, want) {
			t.Errorf("status panel missing %q: %s", want, status.richHTML)
		}
	}
	detail := renderContainerDetailPanel(containerView{Name: "web", Status: "running", UsingImage: "nginx:alpine", ID: "abc123", HaveUpdate: true}, "NAS")
	for _, want := range []string{"🟢 <b>running</b>", "<code>nginx:alpine</code>", "🔔 <b>发现新版本，可更新</b>", "<footer>👇 请点击下方按钮执行操作</footer>"} {
		if !strings.Contains(detail.richHTML, want) {
			t.Errorf("container detail panel missing %q: %s", want, detail.richHTML)
		}
	}
	version := renderVersionPanel("NAS", "2.1.41", "2026-12-07", "2.1.42", "有新版本可更新")
	for _, want := range []string{"<code>2.1.41</code>", "🆕 <b>有新版本可更新</b>"} {
		if !strings.Contains(version.richHTML, want) {
			t.Errorf("version panel missing %q: %s", want, version.richHTML)
		}
	}
	failed := renderTaskProgressPanel("更新容器", "NAS", progressSnapshot{TaskID: "t-2", Percentage: 40, Message: "拉取失败", IsDone: true})
	if !strings.Contains(failed.richHTML, "❌ 更新容器 · 执行失败") {
		t.Errorf("failed progress panel should mark failure: %s", failed.richHTML)
	}
}
