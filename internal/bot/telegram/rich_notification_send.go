package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/mymmrac/telego"
	ta "github.com/mymmrac/telego/telegoapi"
)

const (
	telegramDefaultAPIURL               = "https://api.telegram.org"
	maxRichNotificationResponseBytes    = 1 << 20
	maxRichNotificationDescriptionBytes = 240
)

type richNotificationTransportKey struct{}

type richNotificationTransport struct {
	caller ta.Caller
	apiURL string
}

// withRichNotificationTransport binds the runtime's configured *telegoapi.HTTPCaller.
// apiURL is the bot API server base URL, or empty for Telegram's default server.
func withRichNotificationTransport(ctx context.Context, caller ta.Caller, apiURL string) context.Context {
	if apiURL == "" {
		apiURL = telegramDefaultAPIURL
	}
	return context.WithValue(ctx, richNotificationTransportKey{}, richNotificationTransport{caller, apiURL})
}

type richNotificationHTML struct {
	HTML string `json:"html"`
}

type richTelegramRequest struct {
	ChatID      int64                        `json:"chat_id"`
	MessageID   int                          `json:"message_id,omitempty"`
	RichMessage richNotificationHTML         `json:"rich_message"`
	ReplyMarkup *telego.InlineKeyboardMarkup `json:"reply_markup,omitempty"`
}

func sendRichNotification(ctx context.Context, bot *telego.Bot, chatID int64, richHTML, fallbackHTML string, markup *telego.InlineKeyboardMarkup) error {
	_, err := sendRichTelegramMessage(ctx, bot, chatID, richHTML, fallbackHTML, markup, markup)
	return err
}

func sendRichTelegramMessage(ctx context.Context, bot *telego.Bot, chatID int64, richHTML, fallbackHTML string, markup, fallbackMarkup *telego.InlineKeyboardMarkup) (json.RawMessage, error) {
	rich := richTelegramRequest{ChatID: chatID, RichMessage: richNotificationHTML{HTML: richHTML}, ReplyMarkup: markup}
	result, richErr := requestTelegramRichAPI(ctx, bot, "sendRichMessage", rich)
	var apiErr *ta.Error
	if !errors.As(richErr, &apiErr) || !isRichNotificationRejection(apiErr) {
		return result, richErr
	}

	fallback := telego.SendMessageParams{
		ChatID:    telego.ChatID{ID: chatID},
		Text:      fallbackHTML,
		ParseMode: telego.ModeHTML,
	}
	if fallbackMarkup != nil {
		fallback.ReplyMarkup = fallbackMarkup
	}
	result, fallbackErr := requestTelegramRichAPI(ctx, bot, "sendMessage", &fallback)
	if fallbackErr != nil {
		return nil, errors.Join(richErr, fallbackErr)
	}
	return result, nil
}

// Read both the HTTP status and Bot API envelope. Older telego callers discard
// the envelope on 5xx responses, including the unsupported-method response.
func requestTelegramRichAPI(ctx context.Context, bot *telego.Bot, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if bot == nil || bot.Token() == "" {
		return nil, errors.New("missing Telegram bot configuration")
	}
	transport, _ := ctx.Value(richNotificationTransportKey{}).(richNotificationTransport)
	caller, _ := transport.caller.(*ta.HTTPCaller)
	if caller == nil || caller.Client == nil {
		return nil, errors.New("rich Telegram messaging requires the configured HTTP caller")
	}

	// Retain the configured transport, proxy and timeouts. Treat redirects as the
	// response to this attempt so they cannot replay a token-bearing POST.
	client := *caller.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	token := bot.Token()
	endpoint := strings.TrimRight(transport.apiURL, "/") + "/bot" + token + "/"
	data, err := (ta.DefaultConstructor{}).JSONRequest(params)
	if err != nil {
		return nil, fmt.Errorf("%s: could not encode request", method)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+method, data.Buffer)
	if err != nil {
		return nil, fmt.Errorf("%s: could not construct request", method)
	}
	req.Header.Set(ta.ContentTypeHeader, data.ContentType)
	resp, err := client.Do(req)
	if err != nil {
		return nil, richNotificationTransportError(ctx, method, err)
	}
	defer func() { _ = resp.Body.Close() }()

	status := resp.StatusCode
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRichNotificationResponseBytes+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("%s: %w", method, ctxErr)
		}
		return nil, fmt.Errorf("%s: could not read response (HTTP %d)", method, status)
	}
	if len(body) > maxRichNotificationResponseBytes {
		return nil, fmt.Errorf("%s: response too large (HTTP %d)", method, status)
	}

	var reply struct {
		OK     *bool           `json:"ok"`
		Result json.RawMessage `json:"result"`
		*ta.Error
	}
	successStatus := status >= http.StatusOK && status < http.StatusMultipleChoices
	decodeErr := json.Unmarshal(body, &reply)
	if decodeErr == nil && successStatus && reply.OK != nil && *reply.OK {
		return reply.Result, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	if decodeErr == nil && reply.OK != nil && !*reply.OK && reply.Error != nil && reply.ErrorCode != 0 && (successStatus || status == reply.ErrorCode) {
		reply.Description = safeRichNotificationDescription(reply.Description, token)
		return nil, fmt.Errorf("%s: Telegram API error %d (HTTP %d): %w", method, reply.ErrorCode, status, reply.Error)
	}
	// An explicit HTTP 501 also covers servers that do not return a Bot API envelope.
	if status == http.StatusNotImplemented && (decodeErr != nil || reply.OK == nil) {
		return nil, fmt.Errorf("%s: HTTP %d: %w", method, status, &ta.Error{ErrorCode: status})
	}
	return nil, fmt.Errorf("%s: unexpected response (HTTP %d)", method, status)
}

func safeRichNotificationDescription(description, token string) string {
	// Redact before truncating so a token spanning the cutoff is still removed.
	description = strings.NewReplacer(
		token, telego.DefaultLoggerTokenReplacement,
		strings.ReplaceAll(token, ":", "%3A"), telego.DefaultLoggerTokenReplacement,
		strings.ReplaceAll(token, ":", "%3a"), telego.DefaultLoggerTokenReplacement,
	).Replace(strings.TrimSpace(description))
	if len(description) <= maxRichNotificationDescriptionBytes {
		return description
	}
	end := maxRichNotificationDescriptionBytes - len("...")
	for !utf8.RuneStart(description[end]) {
		end--
	}
	return description[:end] + "..."
}

func richNotificationTransportError(ctx context.Context, method string, err error) error {
	// net/http errors can contain the full request URL, including the bot token.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w", method, ctxErr)
	}
	for _, contextErr := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, contextErr) {
			return fmt.Errorf("%s: %w", method, contextErr)
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%s: HTTP request timed out", method)
	}
	return fmt.Errorf("%s: HTTP request failed", method)
}

func isRichNotificationRejection(apiErr *ta.Error) bool {
	if p := apiErr.Parameters; p != nil && (p.RetryAfter != 0 || p.MigrateToChatID != 0) {
		return false
	}
	description := strings.ToLower(strings.TrimSpace(apiErr.Description))
	switch apiErr.ErrorCode {
	case http.StatusNotImplemented:
		return true
	case http.StatusNotFound:
		switch description {
		case "not found", "not found: method not found", "method not found", "unknown method":
			return true
		}
	case http.StatusBadRequest:
		// Match the error kind before any parser details, which may echo the input.
		description = strings.TrimSpace(strings.TrimPrefix(description, "bad request:"))
		kind, _, _ := strings.Cut(description, ":")
		switch kind {
		case "method not found", "unknown method", "method not implemented", "rich messages are not supported",
			"can't parse rich message", "can't parse rich message json object", "can't parse rich message html",
			"can't parse html", "can't parse entities", "invalid rich message", "rich_message_invalid",
			"object expected as rich message", "rich message must be non-empty", "rich message is too long",
			"message is too long":
			return true
		}
	}
	return false
}
