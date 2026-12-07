package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/mymmrac/telego"
	ta "github.com/mymmrac/telego/telegoapi"
	tu "github.com/mymmrac/telego/telegoutil"
	"github.com/zeromicro/go-zero/core/logx"
)

type telegramPanel struct {
	richHTML     string
	fallbackHTML string
}

func sendRichPanel(ctx context.Context, bot *telego.Bot, chatID int64, richHTML, fallbackHTML string, markup *telego.InlineKeyboardMarkup) (*telego.Message, error) {
	result, err := sendRichTelegramMessage(ctx, bot, chatID, richHTML, fallbackHTML, markup)
	if err != nil {
		return nil, err
	}
	var sent telego.Message
	if json.Unmarshal(result, &sent) != nil || sent.MessageID <= 0 {
		return nil, errors.New("response from Telegram is missing a panel message ID")
	}
	return &sent, nil
}

func editRichPanel(ctx context.Context, bot *telego.Bot, chatID int64, messageID int, richHTML, fallbackHTML string, markup *telego.InlineKeyboardMarkup) error {
	// An explicit empty keyboard also clears the previous page's callbacks.
	if markup == nil {
		markup = emptyPanelKeyboard()
	}
	_, err := requestTelegramRichAPI(ctx, bot, "editMessageText", richTelegramRequest{
		ChatID: chatID, MessageID: messageID, RichMessage: richNotificationHTML{HTML: richHTML}, ReplyMarkup: markup,
	})
	if !canFallbackRichPanel(err) && !isRichPanelTextMissing(err) {
		return err
	}
	params := tu.EditMessageText(tu.ID(chatID), messageID, fallbackHTML).WithParseMode(telego.ModeHTML).WithReplyMarkup(markup)
	_, err = requestTelegramRichAPI(ctx, bot, "editMessageText", params)
	return err
}

func canFallbackRichPanel(err error) bool {
	var apiErr *ta.Error
	return errors.As(err, &apiErr) && (isRichNotificationRejection(apiErr) || isPanelEditRejected(apiErr))
}

func isPanelEditRejected(apiErr *ta.Error) bool {
	if apiErr.ErrorCode != http.StatusBadRequest || apiErr.Parameters != nil {
		return false
	}
	description := strings.ToLower(strings.TrimSpace(apiErr.Description))
	description = strings.TrimSpace(strings.TrimPrefix(description, "bad request:"))
	switch description {
	case "message can't be edited", "message to edit not found", "there is no text in the message to edit",
		"message_edit_type_invalid", "message type cannot be changed", "media_prev_invalid":
		return true
	}
	return false
}

func isRichPanelTextMissing(err error) bool {
	var apiErr *ta.Error
	if !errors.As(err, &apiErr) || apiErr.ErrorCode != http.StatusBadRequest || apiErr.Parameters != nil {
		return false
	}
	description := strings.ToLower(strings.TrimSpace(apiErr.Description))
	description = strings.TrimSpace(strings.TrimPrefix(description, "bad request:"))
	return description == "message text is empty" || description == "text is required"
}

func emptyPanelKeyboard() *telego.InlineKeyboardMarkup {
	return &telego.InlineKeyboardMarkup{InlineKeyboard: [][]telego.InlineKeyboardButton{}}
}

func textTelegramPanel(text string) telegramPanel {
	return telegramPanel{richHTML: richPanelParagraphs(text), fallbackHTML: text}
}

func richPanelParagraphs(text string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if line != "" {
			b.WriteString("<p>" + line + "</p>")
		}
	}
	return b.String()
}

func richPanelFields(heading string, fields [][]string) string {
	return richPanelParagraphs(heading) + notificationTable([]string{"项目", "详情"}, fields)
}

func (p telegramPanel) withPrefix(prefix string) telegramPanel {
	return telegramPanel{
		richHTML:     richPanelParagraphs(prefix) + p.richHTML,
		fallbackHTML: prefix + p.fallbackHTML,
	}
}

func (r *Runtime) sendTelegramPanel(ctx context.Context, chatID int64, panel telegramPanel, markup *telego.InlineKeyboardMarkup) (*telego.Message, error) {
	if panel.richHTML != "" && r.apiCaller != nil {
		return sendRichPanel(r.richContext(ctx), r.bot, chatID, panel.richHTML, panel.fallbackHTML, markup)
	}
	return r.sendTelegramMessageWithRetry(ctx, chatID, panel.fallbackHTML, markup)
}

func (r *Runtime) editTelegramPanel(ctx context.Context, chatID int64, messageID int, panel telegramPanel, markup *telego.InlineKeyboardMarkup) error {
	var err error
	if panel.richHTML != "" && r.apiCaller != nil {
		err = editRichPanel(r.richContext(ctx), r.bot, chatID, messageID, panel.richHTML, panel.fallbackHTML, markup)
	} else {
		if markup == nil {
			markup = emptyPanelKeyboard()
		}
		err = r.editTelegramMessageWithRetry(ctx, chatID, messageID, panel.fallbackHTML, markup)
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
		return nil
	}
	return err
}

// showTelegramPanel returns the active message ID so later edits follow a replacement.
func (r *Runtime) showTelegramPanel(ctx context.Context, chatID int64, messageID int, panel telegramPanel, markup *telego.InlineKeyboardMarkup) int {
	if messageID > 0 {
		err := r.editTelegramPanel(ctx, chatID, messageID, panel, markup)
		if err == nil {
			return messageID
		}
		logx.Errorf("编辑 Telegram 面板失败 chat=%d message=%d: %v", chatID, messageID, err)
		var apiErr *ta.Error
		// A transport error can mean the edit succeeded but the response was lost.
		if !errors.As(err, &apiErr) || !isPanelEditRejected(apiErr) {
			return messageID
		}
	}
	sent, err := r.sendTelegramPanel(ctx, chatID, panel, markup)
	if err != nil {
		logx.Errorf("发送 Telegram 面板失败 chat=%d: %v", chatID, err)
		return messageID
	}
	if sent == nil || sent.MessageID <= 0 {
		return messageID
	}
	if messageID > 0 {
		if _, err := r.bot.EditMessageReplyMarkup(ctx, &telego.EditMessageReplyMarkupParams{
			ChatID:      tu.ID(chatID),
			MessageID:   messageID,
			ReplyMarkup: emptyPanelKeyboard(),
		}); err != nil && !strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
			logx.Errorf("清理 Telegram 旧面板按钮失败 chat=%d message=%d: %v", chatID, messageID, err)
		}
	}
	return sent.MessageID
}

func renderContainerDetailPanel(selected containerView, instanceName string) telegramPanel {
	fields := [][]string{
		{"容器", selected.Name},
		{"状态", selected.Status},
		{"镜像", shorten(selected.UsingImage, 90)},
		{"ID", shorten(selected.ID, 24)},
	}
	if selected.UpdateBlocked {
		fields = append(fields, []string{"更新状态", "黑名单中，已禁止更新"})
	} else if selected.HaveUpdate {
		fields = append(fields, []string{"更新状态", "可更新"})
	}
	heading := fmt.Sprintf("📦 <b>容器菜单</b> · <b>%s</b>", escapeHTML(instanceName))
	var fallback strings.Builder
	fallback.WriteString(heading + "\n\n")
	for i, field := range fields {
		value := "<code>" + escapeHTML(field[1]) + "</code>"
		if i == 0 {
			value = "<b>" + escapeHTML(field[1]) + "</b>"
		}
		fmt.Fprintf(&fallback, "%s: %s\n", field[0], value)
	}
	fallback.WriteString("\n请选择操作：")
	return telegramPanel{richHTML: richPanelFields(heading, fields) + "<p>请选择操作：</p>", fallbackHTML: fallback.String()}
}

func renderStatusPanel(instanceName string, containers, running, updates, images, unused int) telegramPanel {
	heading := fmt.Sprintf("📊 <b>系统状态</b> · <b>%s</b>", escapeHTML(instanceName))
	fields := [][]string{
		{"容器总数", strconv.Itoa(containers)},
		{"运行中", strconv.Itoa(running)},
		{"可更新容器", strconv.Itoa(updates)},
		{"镜像总数", strconv.Itoa(images)},
		{"可清理镜像", strconv.Itoa(unused)},
	}
	var fallback strings.Builder
	fallback.WriteString(heading + "\n")
	for _, field := range fields {
		fmt.Fprintf(&fallback, "\n%s: <b>%s</b>", field[0], field[1])
	}
	return telegramPanel{
		richHTML:     richPanelFields(heading, fields),
		fallbackHTML: fallback.String(),
	}
}

func renderVersionPanel(instanceName, localVersion, buildDate, remoteVersion, status string) telegramPanel {
	heading := fmt.Sprintf("🏷 <b>版本信息</b> · <b>%s</b>", escapeHTML(instanceName))
	return telegramPanel{
		richHTML: richPanelFields(heading, [][]string{
			{"本地版本", localVersion}, {"构建时间", buildDate}, {"远端版本", remoteVersion}, {"状态", status},
		}),
		fallbackHTML: fmt.Sprintf("%s\n\n本地版本: <code>%s</code>\n构建时间: <code>%s</code>\n远端版本: <code>%s</code>\n状态: %s",
			heading, escapeHTML(localVersion), escapeHTML(buildDate), escapeHTML(remoteVersion), escapeHTML(status)),
	}
}
