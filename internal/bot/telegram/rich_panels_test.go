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
	for _, fragment := range []string{"<table bordered striped compact>", "NAS&lt;&amp;", "last&lt;&amp;", "last:latest", "第 2/2 页"} {
		if !strings.Contains(panel.richHTML, fragment) {
			t.Errorf("rich page missing %q: %s", fragment, panel.richHTML)
		}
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

type panelTestRoundTripper func(*http.Request) (*http.Response, error)

func (f panelTestRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type expectedPanelRequest struct {
	method    string
	messageID int
	rich      bool
	status    int
	response  string
	callback  string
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
	if !strings.Contains(panel.richHTML, "67%") || !strings.Contains(panel.richHTML, "<pre>&lt;tag&gt;</pre>") {
		t.Fatalf("progress table missing percentage or escaped logs: %s", panel.richHTML)
	}
	for _, want := range []bool{false, false, true} {
		if got := r.editProgressPanel(context.Background(), 12, 27, panel); got != want {
			t.Fatalf("edit success = %v, want %v", got, want)
		}
	}
}
