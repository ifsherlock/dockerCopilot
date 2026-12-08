package telegram

import (
	"context"
	"fmt"
	"html"
	"strings"

	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
)

func renderSelectableList(title, instance, total string, page, totalPages int, rows [][]telego.InlineKeyboardButton) telegramPanel {
	summary := fmt.Sprintf("%s · %s", shorten(instance, 80), total)
	if totalPages > 1 {
		summary += fmt.Sprintf(" · 第 %d/%d 页", page+1, totalPages)
	}
	var rich strings.Builder
	rich.WriteString(richPanelHeading(title))
	rich.WriteString("<p>" + escapeHTML(summary) + "</p>")
	for _, row := range rows {
		rich.WriteString(`<tg-button-row align="left">`)
		for _, button := range row {
			fmt.Fprintf(&rich, `<tg-button type="callback_data" style="link" data="%s">%s</tg-button>`,
				html.EscapeString(button.CallbackData), escapeHTML(button.Text))
		}
		rich.WriteString("</tg-button-row>")
	}
	return telegramPanel{
		richHTML:       rich.String(),
		fallbackHTML:   "<b>" + escapeHTML(title) + "</b>\n" + escapeHTML(summary),
		fallbackMarkup: tu.InlineKeyboard(rows...),
	}
}

func renderContainersPage(items []containerView, instanceName, selectedID string, page int) telegramPanel {
	const pageSize = 8
	page, totalPages, start, end := paginate(len(items), page, pageSize)
	rows := make([][]telego.InlineKeyboardButton, 0, end-start+2)
	for i, item := range items[start:end] {
		icon := containerStatusIcon(item.Status)
		if item.ID == selectedID && selectedID != "" {
			icon = "✅"
		}
		label := icon + " " + shorten(item.Name, 65)
		if item.UpdateBlocked {
			label += " · 🚫"
		} else if item.HaveUpdate {
			label += " · 🆙"
		}
		rows = append(rows, tu.InlineKeyboardRow(
			tu.InlineKeyboardButton(label).WithCallbackData(fmt.Sprintf("containers_pick:%d:%d", page, start+i)),
		))
	}
	rows = append(rows, paginationRow("containers_page", page, totalPages)...)
	rows = append(rows, tu.InlineKeyboardRow(
		tu.InlineKeyboardButton("刷新").WithCallbackData(fmt.Sprintf("containers_page:%d", page)),
		tu.InlineKeyboardButton("返回").WithCallbackData("containers_close:"),
	))
	return renderSelectableList("📦 容器", instanceName, fmt.Sprintf("%d 个容器", len(items)), page, totalPages, rows)
}

func renderImagesPage(items []imageView, instanceName string, page int) telegramPanel {
	const pageSize = 8
	page, totalPages, start, end := paginate(len(items), page, pageSize)
	rows := make([][]telego.InlineKeyboardButton, 0, end-start+2)
	for i, item := range items[start:end] {
		name := item.Name
		if tag := strings.ToLower(strings.TrimSpace(item.Tag)); tag != "" && tag != "none" && tag != "<none>" {
			name += ":" + item.Tag
		}
		icon := "⚪"
		switch item.UsageState {
		case "running":
			icon = "🟢"
		case "stopped":
			icon = "⏸"
		}
		label := icon + " " + shorten(name, 65)
		if item.Size != "" {
			label += " · " + item.Size
		}
		rows = append(rows, tu.InlineKeyboardRow(
			tu.InlineKeyboardButton(label).WithCallbackData(fmt.Sprintf("image:%d:%d", page, start+i)),
		))
	}
	rows = append(rows, paginationRow("images_page", page, totalPages)...)
	rows = append(rows, tu.InlineKeyboardRow(
		tu.InlineKeyboardButton("刷新").WithCallbackData(fmt.Sprintf("images_page:%d", page)),
		tu.InlineKeyboardButton("清理镜像").WithCallbackData(fmt.Sprintf("image_cleanup_menu:%d", page)),
		tu.InlineKeyboardButton("返回").WithCallbackData("cancel:"),
	))
	return renderSelectableList("🖼 镜像", instanceName, fmt.Sprintf("%d 个镜像", len(items)), page, totalPages, rows)
}

func (r *Runtime) showImageCleanupMenu(ctx context.Context, chatID int64, messageID, page int) {
	panel := textTelegramPanel("🧹 <b>清理镜像</b>")
	markup := tu.InlineKeyboard(
		tu.InlineKeyboardRow(
			tu.InlineKeyboardButton("清理无用镜像").WithCallbackData(fmt.Sprintf("confirm_clean_images:%d", page)),
			tu.InlineKeyboardButton("强制删除无用").WithCallbackData(fmt.Sprintf("confirm_clean_images_force:%d", page)),
		),
		tu.InlineKeyboardRow(
			tu.InlineKeyboardButton("返回镜像列表").WithCallbackData(fmt.Sprintf("back_images:%d", page)),
		),
	)
	r.showTelegramPanel(ctx, chatID, messageID, panel, markup)
}
