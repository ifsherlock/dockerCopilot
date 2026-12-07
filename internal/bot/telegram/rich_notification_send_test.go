package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mymmrac/telego"
	ta "github.com/mymmrac/telego/telegoapi"
)

const richNotificationTestToken = "123456:abcdefghijklmnopqrstuvwxyzABCDEFGHI"

type richNotificationTestLogger struct{ t *testing.T }

func (l richNotificationTestLogger) Debugf(format string, args ...any) {
	l.t.Errorf("unexpected telego log: "+format, args...)
}

func (l richNotificationTestLogger) Errorf(format string, args ...any) {
	l.t.Errorf("unexpected telego log: "+format, args...)
}

func newRichNotificationTestBot(t *testing.T, ctx context.Context, client *http.Client, apiURL string) (context.Context, *telego.Bot) {
	t.Helper()
	caller := &ta.HTTPCaller{Client: client}
	bot, err := telego.NewBot(richNotificationTestToken, telego.WithAPICaller(caller), telego.WithLogger(richNotificationTestLogger{t}))
	if err != nil {
		t.Fatal(err)
	}
	return withRichNotificationTransport(ctx, caller, apiURL), bot
}

func TestSendRichNotification(t *testing.T) {
	const success = `{"ok":true,"result":{"message_id":1}}`
	const oldMethod = `{"ok":false,"error_code":404,"description":"Not Found: method not found"}`
	const formatError = `{"ok":false,"error_code":400,"description":"Bad Request: can't parse rich message HTML: invalid tag"}`
	const richHTML = "<h2>Updates</h2><p>A &amp; B</p>"
	const fallbackHTML = "<b>Updates</b>\nA &amp; B"
	const chatID int64 = -1001234567890

	markup := &telego.InlineKeyboardMarkup{InlineKeyboard: [][]telego.InlineKeyboardButton{{{Text: "Open", CallbackData: "details"}}}}
	markupJSON, err := json.Marshal(markup)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		status         int
		body           string
		omitMarkup     bool
		fallback       bool
		fallbackStatus int
		fallbackBody   string
		wantErr        []string
	}{
		{name: "rich success", status: 200, body: success},
		{name: "nil markup on both attempts", status: 404, body: oldMethod, omitMarkup: true, fallback: true},
		{name: "old method", status: 404, body: oldMethod, fallback: true},
		{name: "not implemented", status: 501, body: "Not Implemented", fallback: true},
		{name: "format rejected", status: 400, body: formatError, fallback: true},
		{name: "format rejection in successful HTTP response", status: 200, body: formatError, fallback: true},
		{name: "both rejected", status: 400, body: formatError, fallback: true, fallbackStatus: 403,
			fallbackBody: `{"ok":false,"error_code":403,"description":"Forbidden: ` + richNotificationTestToken + `"}`,
			wantErr:      []string{"sendRichMessage: Telegram API error 400", "invalid tag", "sendMessage: Telegram API error 403", "Forbidden: BOT_TOKEN"}},
		{name: "bounded parser diagnostic", status: 400, fallback: true, fallbackStatus: 400, fallbackBody: formatError,
			body:    `{"ok":false,"error_code":400,"description":"Bad Request: can't parse rich message HTML: invalid ` + url.QueryEscape(richNotificationTestToken) + `\n` + strings.Repeat("x", 300) + `end of parser details"}`,
			wantErr: []string{`invalid BOT_TOKEN\n`, `..."`}},
		{name: "unknown chat", status: 400, body: `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, wantErr: []string{"400"}},
		{name: "unrelated 400 mentions HTML", status: 400, body: `{"ok":false,"error_code":400,"description":"Bad Request: invalid callback data: can't parse rich message HTML"}`, wantErr: []string{"400"}},
		{name: "structured 404 for a different reason", status: 404, body: `{"ok":false,"error_code":404,"description":"Chat not found"}`, wantErr: []string{"404"}},
		{name: "generic proxy 404", status: 404, body: "404 page not found", wantErr: []string{"404"}},
		{name: "unauthorized", status: 401, body: `{"ok":false,"error_code":401,"description":"Unauthorized"}`, wantErr: []string{"401"}},
		{name: "forbidden", status: 403, body: `{"ok":false,"error_code":403,"description":"Forbidden"}`, wantErr: []string{"403"}},
		{name: "rate limit", status: 429, body: `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":10}}`, wantErr: []string{"429"}},
		{name: "gateway error with conflicting envelope", status: 502, body: oldMethod, wantErr: []string{"502"}},
		{name: "malformed success response", status: 200, body: `{"ok":`, wantErr: []string{"unexpected response"}},
		{name: "redirect", status: 307, body: "Temporary Redirect", wantErr: []string{"307"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type request struct {
				method string
				path   string
				header string
				body   string
			}
			requests := make(chan request, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				requests <- request{r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(body)}
				status, reply := tc.status, tc.body
				if strings.HasSuffix(r.URL.Path, "/sendMessage") {
					status, reply = http.StatusOK, success
					if tc.fallbackStatus != 0 {
						status, reply = tc.fallbackStatus, tc.fallbackBody
					}
				}
				if r.URL.Path == "/redirected" {
					status, reply = http.StatusOK, success
				}
				if status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/redirected")
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, reply)
			}))
			defer server.Close()

			ctx, bot := newRichNotificationTestBot(t, context.Background(), server.Client(), server.URL)
			sentMarkup := markup
			if tc.omitMarkup {
				sentMarkup = nil
			}
			err := sendRichNotification(ctx, bot, chatID, richHTML, fallbackHTML, sentMarkup)
			assertRichNotificationError(t, err, tc.wantErr...)
			if err != nil && strings.Contains(err.Error(), "end of parser details") {
				t.Errorf("error includes diagnostic text beyond the bound: %v", err)
			}

			methods := []string{"sendRichMessage"}
			if tc.fallback {
				methods = append(methods, "sendMessage")
			}
			if len(requests) != len(methods) {
				t.Fatalf("got %d requests, want %v", len(requests), methods)
			}
			for _, method := range methods {
				got := <-requests
				if got.path != "/bot"+richNotificationTestToken+"/"+method || got.method != http.MethodPost || got.header != "application/json" {
					t.Errorf("expected JSON POST to %s, got %s %s (%s)", method, got.method, got.path, got.header)
				}
				want := map[string]any{"chat_id": float64(chatID)}
				if method == "sendRichMessage" {
					want["rich_message"] = map[string]any{"html": richHTML}
				} else {
					want["text"], want["parse_mode"] = fallbackHTML, "HTML"
				}
				if sentMarkup != nil {
					var decoded any
					if err := json.Unmarshal(markupJSON, &decoded); err != nil {
						t.Fatal(err)
					}
					want["reply_markup"] = decoded
				}
				var payload map[string]any
				if err := json.Unmarshal([]byte(got.body), &payload); err != nil || !reflect.DeepEqual(payload, want) {
					t.Errorf("%s payload = %s, want %v (decode error: %v)", method, got.body, want, err)
				}
			}
		})
	}
}

type richNotificationRoundTripper func(*http.Request) (*http.Response, error)

func (f richNotificationRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type richNotificationBrokenBody struct{}

func (richNotificationBrokenBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (richNotificationBrokenBody) Close() error             { return nil }

func TestSendRichNotificationTransportFailures(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cancel       bool
		failFallback bool
		brokenBody   bool
		wantRequests int
		wantErr      []string
		wantContext  error
	}{
		{name: "ambiguous send failure", wantRequests: 1, wantErr: []string{"sendRichMessage: HTTP request failed"}},
		{name: "canceled in flight", cancel: true, wantRequests: 1, wantErr: []string{"context canceled"}, wantContext: context.Canceled},
		{name: "incomplete 501 response", brokenBody: true, wantRequests: 1, wantErr: []string{"could not read response (HTTP 501)"}},
		{name: "fallback transport failure", failFallback: true, wantRequests: 2,
			wantErr: []string{"sendRichMessage: Telegram API error 404", "sendMessage: HTTP request failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			requests := 0
			client := &http.Client{Transport: richNotificationRoundTripper(func(req *http.Request) (*http.Response, error) {
				requests++
				if tc.brokenBody {
					return &http.Response{StatusCode: 501, Body: richNotificationBrokenBody{}}, nil
				}
				if tc.failFallback && strings.HasSuffix(req.URL.Path, "/sendRichMessage") {
					return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":404,"description":"Not Found: method not found"}`))}, nil
				}
				if tc.cancel {
					cancel()
				}
				return nil, fmt.Errorf("connection reset after POST to %s", req.URL)
			})}
			ctx, bot := newRichNotificationTestBot(t, ctx, client, "https://telegram.test")
			err := sendRichNotification(ctx, bot, 42, "rich", "fallback", nil)
			assertRichNotificationError(t, err, tc.wantErr...)
			if requests != tc.wantRequests {
				t.Errorf("got %d requests, want %d", requests, tc.wantRequests)
			}
			if tc.wantContext != nil && !errors.Is(err, tc.wantContext) {
				t.Errorf("error = %v, want errors.Is(%v)", err, tc.wantContext)
			}
		})
	}
}

func TestSendRichNotificationRequiresTransport(t *testing.T) {
	client := &http.Client{Transport: richNotificationRoundTripper(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected request")
		return nil, nil
	})}
	ctx, bot := newRichNotificationTestBot(t, context.Background(), client, "https://telegram.test")
	assertRichNotificationError(t, sendRichNotification(context.Background(), bot, 42, "rich", "fallback", nil), "requires the configured HTTP caller")

	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if err := sendRichNotification(expired, bot, 42, "rich", "fallback", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context deadline exceeded", err)
	}
}

func assertRichNotificationError(t *testing.T, err error, want ...string) {
	t.Helper()
	if (err == nil) != (len(want) == 0) {
		t.Fatalf("error = %v, want %v", err, want)
	}
	if err == nil {
		return
	}
	if strings.Contains(err.Error(), richNotificationTestToken) || strings.Contains(err.Error(), url.QueryEscape(richNotificationTestToken)) || strings.Contains(err.Error(), "telegram.test") {
		t.Errorf("error exposes request details: %v", err)
	}
	for _, fragment := range want {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("error = %v, want %q", err, fragment)
		}
	}
}
