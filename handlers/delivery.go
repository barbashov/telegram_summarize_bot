package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/barbashov/telegramify-markdown-go"
	"github.com/mymmrac/telego/telegoapi"
	tu "github.com/mymmrac/telego/telegoutil"
	"telegram_summarize_bot/db"
	"telegram_summarize_bot/logger"
)

type commandKey struct{}

// A queued command runs synchronously. SaveDelivery completes its job in
// the same transaction, whereas a storage failure must leave it retryable.
type commandRun struct {
	id           int64
	saved, retry bool
}

func currentCommand(ctx context.Context) *commandRun {
	run, _ := ctx.Value(commandKey{}).(*commandRun)
	return run
}

func retryCommand(ctx context.Context) {
	if run := currentCommand(ctx); run != nil {
		run.retry = true
	}
}

func deliveryKey(ctx context.Context, chatID, statusID int64) string {
	if run := currentCommand(ctx); run != nil {
		return fmt.Sprintf("update:%d", run.id)
	}
	return fmt.Sprintf("reply:%d:%d", chatID, statusID)
}

func (b *Bot) DeliverSummary(ctx context.Context, chatID, statusID int64, markdown string) bool {
	return b.deliver(ctx, db.Delivery{Key: deliveryKey(ctx, chatID, statusID), ChatID: chatID, StatusID: statusID}, markdown)
}

func (b *Bot) deliver(ctx context.Context, delivery db.Delivery, markdown string) bool {
	run := currentCommand(ctx)
	if run != nil {
		delivery.UpdateID = run.id
	}
	for _, chunk := range telegramify.RenderChunks(markdown, telegramMessageLimit) {
		delivery.Parts = append(delivery.Parts, db.DeliveryPart{Markdown: chunk.MarkdownV2, Text: chunk.Text})
	}
	const maxParts = 10
	if len(delivery.Parts) > maxParts {
		const note = "⚠️ Сводка слишком длинная, показаны первые 9 частей"
		delivery.Parts = append(delivery.Parts[:maxParts-1], db.DeliveryPart{Markdown: note, Text: note})
	}
	for attempt := 0; ; attempt++ {
		err := b.db.SaveDelivery(ctx, delivery)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return false
		}
		if attempt < 2 && sleepCtx(ctx, time.Duration(attempt+1)*time.Second) {
			continue
		}
		logger.Error().Err(err).Msg("failed to persist summary")
		retryCommand(ctx)
		if delivery.Daily != "" {
			if e := b.db.SetDailyRun(ctx, delivery.ChatID, delivery.Checkpoint, "retry"); e != nil {
				logger.Error().Err(e).Msg("save daily retry")
			}
		}
		if delivery.StatusID != 0 {
			_ = b.editMessage(ctx, delivery.ChatID, delivery.StatusID, "Не удалось сохранить сводку. Повторю попытку позже.")
		}
		return false
	}
	if run != nil {
		run.saved = true
	}
	return b.resumeDelivery(ctx, delivery.Key)
}

func (b *Bot) resumeDelivery(ctx context.Context, key string) bool {
	if _, busy := b.deliveries.LoadOrStore(key, struct{}{}); busy {
		return false
	}
	defer b.deliveries.Delete(key)
	d, err := b.db.GetDelivery(ctx, key)
	if err != nil || d == nil {
		return false
	}
	if d.NextAt > time.Now().Unix() || d.Daily != "" && d.Attempts >= scheduledMaxAttempts {
		return false
	}
	if d.Group {
		allowed, err := b.db.IsGroupAllowed(ctx, d.ChatID)
		if err != nil {
			return false
		}
		if !allowed {
			_ = b.db.CancelDelivery(ctx, key)
			return false
		}
	}
	for d.NextPart < len(d.Parts) {
		if err := b.sendDeliveryPart(ctx, d); err != nil {
			if ctx.Err() != nil {
				return false
			}
			var apiErr *telegoapi.Error
			delay := min(30*time.Second<<uint(min(d.Attempts, 6)), 30*time.Minute)
			maxAttempts := 8
			if d.Daily != "" {
				delay = scheduledRetryDelay
				maxAttempts = scheduledMaxAttempts
			}
			if errors.As(err, &apiErr) && apiErr.Parameters != nil {
				delay = max(delay, time.Duration(apiErr.Parameters.RetryAfter)*time.Second)
			}
			if d.Attempts+1 >= maxAttempts {
				if err := b.db.FailDelivery(ctx, d); err != nil {
					logger.Error().Err(err).Msg("record exhausted summary delivery")
				}
				return false
			}
			_ = b.db.InsertBotEvent(ctx, "delivery_retry", time.Now(), 0)
			if err := b.db.DelayDelivery(ctx, key, time.Now().Add(delay)); err != nil {
				logger.Error().Err(err).Msg("reschedule summary delivery")
			}
			return false
		}
		if err := b.db.ConfirmPart(ctx, d); err != nil {
			logger.Error().Err(err).Msg("confirm summary delivery")
			return false
		}
		d.NextPart++
	}
	return true
}

func (b *Bot) sendDeliveryPart(ctx context.Context, d *db.Delivery) error {
	part := d.Parts[d.NextPart]
	if d.NextPart == 0 && d.StatusID != 0 {
		err := b.editFormatted(ctx, d.ChatID, d.StatusID, part.Markdown)
		var apiErr *telegoapi.Error
		if err == nil || (errors.As(err, &apiErr) && strings.Contains(apiErr.Description, "message is not modified")) {
			return nil
		}
		if !errors.As(err, &apiErr) || apiErr.ErrorCode != 400 {
			return err
		}
		if part.Text != "" && strings.Contains(apiErr.Description, "parse entities") {
			_ = b.db.InsertBotEvent(ctx, "delivery_plain", time.Now(), 0)
			err := b.editMessage(ctx, d.ChatID, d.StatusID, part.Text)
			if errors.As(err, &apiErr) && strings.Contains(apiErr.Description, "message is not modified") {
				return nil
			}
			return err
		}
	}
	err := b.sendFormattedFinal(ctx, d.ChatID, part.Markdown)
	var apiErr *telegoapi.Error
	if part.Text != "" && errors.As(err, &apiErr) && apiErr.ErrorCode == 400 && strings.Contains(apiErr.Description, "parse entities") {
		_ = b.db.InsertBotEvent(ctx, "delivery_plain", time.Now(), 0)
		_, err = b.telegram.SendMessage(ctx, tu.Message(tu.ID(d.ChatID), part.Text))
	}
	return err
}

func (b *Bot) deliveryWorker(ctx context.Context) {
	for ctx.Err() == nil {
		if err := b.db.ExpireDeliveries(ctx); err != nil {
			logger.Error().Err(err).Msg("purge expired deliveries")
		}
		keys, err := b.db.DueDeliveries(ctx)
		if err != nil {
			logger.Error().Err(err).Msg("load due summary deliveries")
		}
		var wg sync.WaitGroup
		slots := make(chan struct{}, 4)
		for _, key := range keys {
			select {
			case slots <- struct{}{}:
				wg.Go(func() { defer func() { <-slots }(); b.resumeDelivery(ctx, key) })
			case <-ctx.Done():
				wg.Wait()
				return
			}
		}
		wg.Wait()
		sleepCtx(ctx, 3*time.Second)
	}
}
