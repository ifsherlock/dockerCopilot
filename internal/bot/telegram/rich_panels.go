package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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

func richPanelHeading(title string) string {
	return "<h3>" + escapeHTML(title) + "</h3>"
}

func renderKeyValuePanel(title string, fields []richField, footer string) telegramPanel {
	var rich, fallback strings.Builder
	rich.WriteString(richPanelHeading(title))
	rich.WriteString(richKeyValueTable(fields))
	if footer != "" {
		rich.WriteString("<footer>" + escapeHTML(footer) + "</footer>")
	}

	fallback.WriteString("<b>" + escapeHTML(title) + "</b>\n")
	for _, field := range fields {
		fallback.WriteString("\n" + escapeHTML(field.label) + "：" + field.value.fallback)
	}
	if footer != "" {
		fallback.WriteString("\n\n<i>" + escapeHTML(footer) + "</i>")
	}
	return telegramPanel{richHTML: rich.String(), fallbackHTML: fallback.String()}
}

func (p telegramPanel) withPrefix(prefix string) telegramPanel {
	if strings.TrimSpace(prefix) == "" {
		return p
	}
	return telegramPanel{
		richHTML:     "<blockquote>" + richPanelParagraphs(prefix) + "</blockquote>" + p.richHTML,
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

func containerStatusIcon(status string) string {
	lower := strings.ToLower(strings.TrimSpace(status))
	switch {
	case strings.Contains(lower, "running") || strings.HasPrefix(lower, "up"):
		return "🟢"
	case strings.Contains(lower, "paused"):
		return "⏸️"
	case strings.Contains(lower, "restarting"):
		return "🔄"
	case strings.Contains(lower, "exited") || strings.Contains(lower, "stopped") || strings.Contains(lower, "dead"):
		return "⚪"
	case strings.Contains(lower, "created"):
		return "🟡"
	default:
		return "⚪"
	}
}

func versionStatusIcon(status string) string {
	lower := strings.ToLower(strings.TrimSpace(status))
	switch {
	case strings.Contains(status, "新版本") || strings.Contains(status, "可更新") || strings.Contains(status, "有更新"):
		return "🆕"
	case strings.Contains(status, "最新"):
		return "✅"
	case strings.Contains(status, "失败") || strings.Contains(status, "异常") || strings.Contains(status, "未知") || strings.Contains(lower, "error"):
		return "⚠️"
	default:
		return "ℹ️"
	}
}

func renderContainerDetailPanel(selected containerView, instanceName string) telegramPanel {
	fields := []richField{
		{label: "🏷 容器名称", value: richBoldCell(selected.Name)},
		{label: "📌 运行状态", value: richIconBoldCell(containerStatusIcon(selected.Status), selected.Status)},
		{label: "📦 当前镜像", value: richCodeCell(shorten(selected.UsingImage, 90))},
		{label: "🆔 容器 ID", value: richCodeCell(shorten(selected.ID, 24))},
	}
	switch {
	case selected.UpdateBlocked:
		fields = append(fields, richField{label: "🚫 更新状态", value: richBoldCell("黑名单中，已禁止更新")})
	case selected.HaveUpdate:
		fields = append(fields, richField{label: "🆙 更新状态", value: richIconBoldCell("🔔", "发现新版本，可更新")})
	default:
		fields = append(fields, richField{label: "✅ 更新状态", value: richPlainCell("已是最新")})
	}
	return renderKeyValuePanel(fmt.Sprintf("📦 容器菜单 · %s", instanceName), fields, "👇 请点击下方按钮执行操作")
}

func renderStatusPanel(instanceName string, containers, running, updates, images, unused int) telegramPanel {
	updatesValue := richIconBoldCell("✅", "0 个")
	if updates > 0 {
		updatesValue = richIconBoldCell("🔔", fmt.Sprintf("%d 个", updates))
	}
	unusedValue := richIconBoldCell("✅", "0 个")
	if unused > 0 {
		unusedValue = richIconBoldCell("🟡", fmt.Sprintf("%d 个", unused))
	}
	fields := []richField{
		{label: "📦 容器总数", value: richBoldCell(fmt.Sprintf("%d 个", containers))},
		{label: "🟢 运行中", value: richBoldCell(fmt.Sprintf("%d 个", running))},
		{label: "🆙 可更新容器", value: updatesValue},
		{label: "🖼 镜像总数", value: richBoldCell(fmt.Sprintf("%d 个", images))},
		{label: "🧹 可清理镜像", value: unusedValue},
	}
	return renderKeyValuePanel(fmt.Sprintf("📊 系统状态 · %s", instanceName), fields, "")
}

func renderVersionPanel(instanceName, localVersion, buildDate, remoteVersion, status string) telegramPanel {
	fields := []richField{
		{label: "📦 本地版本", value: richCodeCell(localVersion)},
		{label: "🕒 构建时间", value: richCodeCell(buildDate)},
		{label: "☁️ 远端版本", value: richCodeCell(remoteVersion)},
		{label: "📌 版本状态", value: richIconBoldCell(versionStatusIcon(status), status)},
	}
	return renderKeyValuePanel(fmt.Sprintf("🏷 版本信息 · %s", instanceName), fields, "")
}
