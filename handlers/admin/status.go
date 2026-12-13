package admin

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"telegram_summarize_bot/logger"
	"telegram_summarize_bot/metrics"

	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
)

func (a *Admin) handleStatus(ctx context.Context, chatID int64) {
	defer a.metrics.TelegramSend.Start()()
	keyboard := tu.InlineKeyboard(
		tu.InlineKeyboardRow(
			telego.InlineKeyboardButton{Text: "llm_cluster", CallbackData: "lat:llm_cluster"},
			telego.InlineKeyboardButton{Text: "llm_summarize", CallbackData: "lat:llm_summarize"},
		),
		tu.InlineKeyboardRow(
			telego.InlineKeyboardButton{Text: "telegram_send", CallbackData: "lat:telegram_send"},
			telego.InlineKeyboardButton{Text: "telegram_edit", CallbackData: "lat:telegram_edit"},
		),
		tu.InlineKeyboardRow(
			telego.InlineKeyboardButton{Text: "db_add", CallbackData: "lat:db_add"},
			telego.InlineKeyboardButton{Text: "db_get", CallbackData: "lat:db_get"},
		),
	)
	report := a.metrics.Polling().Report(time.Now())
	if q, e := a.db.QueueStats(ctx); e == nil {
		report += fmt.Sprintf("\n\n📬 Незавершённых команд: %d, самая старая: %d с\nСводок к доставке: %d\nЗа сутки доставлено: %d, ошибок: %d\nПовторов доставки: %d, без форматирования: %d", q.Commands, q.OldestSeconds, q.Deliveries, q.Delivered, q.Failed, q.Retries, q.Fallbacks)
	} else {
		logger.Warn().Err(e).Msg("read queue metrics")
	}
	if stats, ok := a.summarizer.(interface{ VisionStats() (int64, int64, int) }); ok {
		hits, misses, active := stats.VisionStats()
		if hits+misses > 0 {
			report += fmt.Sprintf("\nИзображения с запуска: из кеша %d из %d, в работе %d", hits, hits+misses, active)
		}
	}
	report += "\n\n" + a.metrics.FormatStatusReport(a.cfg.Model)
	if units := utf16.Encode([]rune(report)); len(units) > 4096 {
		end := 4095
		if units[end-1] >= 0xD800 && units[end-1] <= 0xDBFF {
			end--
		}
		report = string(utf16.Decode(units[:end])) + "…"
	}
	_, err := a.telegram.SendMessage(ctx,
		tu.Message(tu.ID(chatID), report).
			WithReplyMarkup(keyboard),
	)
	if err != nil {
		logger.Error().Err(err).Int64("chat_id", chatID).Msg("failed to send status with keyboard")
		a.metrics.RecordError("telegram_send", err.Error())
	}
}

// HandleCallbackQuery processes inline button presses for metric deep-dives.
func (a *Admin) HandleCallbackQuery(ctx context.Context, cq *telego.CallbackQuery) {
	_ = a.telegram.AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
		CallbackQueryID: cq.ID,
	})

	if !a.cfg.IsAdminUser(cq.From.ID) {
		return
	}
	// Defense-in-depth: callback buttons are only ever attached to admin DMs,
	// so the originating message must live in the admin's private chat
	// (chat ID == user ID). Reject anything else to keep group chats out of
	// the admin callback path even if a future change ships a button to one.
	if cq.Message == nil || cq.Message.GetChat().ID != cq.From.ID {
		return
	}

	data := cq.Data
	if strings.HasPrefix(data, "inst:") {
		a.handleInstructionsCallback(ctx, cq)
		return
	}

	if !strings.HasPrefix(data, "lat:") {
		return
	}
	metricName := strings.TrimPrefix(data, "lat:")

	validMetrics := map[string]bool{
		"llm_cluster": true, "llm_summarize": true,
		"telegram_send": true, "telegram_edit": true,
		"db_add": true, "db_get": true,
	}
	if !validMetrics[metricName] {
		return
	}

	detail := a.metrics.CachedLatency(metricName)
	text := metrics.FormatLatencyDeepDive(metricName, detail)

	if cq.Message != nil {
		a.deps.SendMessage(ctx, cq.Message.GetChat().ID, text)
	}
}
