package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/mymmrac/telego"
	"telegram_summarize_bot/db"
	"telegram_summarize_bot/logger"
)

const heartbeatPath = "/tmp/telegram_summarize_bot.heartbeat"

func (b *Bot) poll(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var last atomic.Int64
	mark := func() {
		// File content contains no application data.
		if err := writeHeartbeat(); err != nil {
			logger.Warn().Err(err).Msg("write polling heartbeat")
		}
	}
	last.Store(time.Now().Unix())
	mark()
	watchdog := make(chan struct{})
	go func() {
		defer close(watchdog)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if now.Unix()-last.Load() >= 180 {
					cancel()
					return
				}
			}
		}
	}()

	params := &telego.GetUpdatesParams{Timeout: 50, AllowedUpdates: []string{
		"message", "edited_message", "my_chat_member", "callback_query",
	}}
	for ctx.Err() == nil {
		updates, err := b.telegram.GetUpdates(ctx, params)
		if ctx.Err() != nil {
			break
		}
		outage := b.metrics.ObservePoll(time.Now(), err == nil)
		if err != nil {
			b.metrics.RecordError("poll_api", "Не удалось получить обновления Telegram")
		} else {
			if outage >= 3*time.Minute {
				logger.Info().Dur("duration", outage).Msg("Telegram polling recovered")
				b.inflight.Go(func() {
					notifyCtx, stop := context.WithTimeout(ctx, 10*time.Second)
					defer stop()
					b.NotifyUsers(notifyCtx, fmt.Sprintf("✅ Получение обновлений восстановлено. Сбой длился %s.", outage.Round(time.Second)))
				})
			}
			if len(updates) == 0 {
				params.Offset = 0
			}
			for _, update := range updates {
				// Finish a bounded write when shutdown arrives during ingestion.
				writeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				err = b.queueUpdate(writeCtx, update)
				stop()
				b.metrics.ObserveWrite(time.Now(), err == nil)
				if err != nil {
					b.metrics.RecordError("poll_storage", "Не удалось записать обновление Telegram")
					break
				}
				params.Offset = update.UpdateID + 1
				if ctx.Err() != nil {
					break
				}
			}
		}
		if ctx.Err() != nil {
			break
		}
		// Keep the liveness watchdog ticking on network failures, but only
		// refresh Docker health after a complete, successful ingestion cycle.
		last.Store(time.Now().Unix())
		if err == nil {
			mark()
		} else {
			logger.Warn().Msg("Telegram polling or update persistence failed; retrying")
			sleepCtx(ctx, 3*time.Second)
		}
	}
	<-watchdog
	if time.Now().Unix()-last.Load() >= 180 {
		return fmt.Errorf("telegram polling watchdog timed out")
	}
	return nil
}

func (b *Bot) updateWorker(ctx context.Context) {
	for ctx.Err() == nil {
		jobs, err := b.db.PendingUpdates(ctx, 64)
		if err != nil {
			logger.Error().Err(err).Msg("read Telegram command queue")
		}
		for _, job := range jobs {
			var update telego.Update
			if err := json.Unmarshal(job.Payload, &update); err != nil {
				logger.Error().Int64("update_id", job.ID).Msg("invalid Telegram command in queue")
				_ = b.db.FinishUpdate(ctx, job.ID)
				continue
			}
			chatID := updateChatID(update)
			if _, busy := b.activeUpdates.LoadOrStore(chatID, struct{}{}); busy {
				continue
			}
			select {
			case b.sem <- struct{}{}:
			case <-ctx.Done():
				b.activeUpdates.Delete(chatID)
				return
			}
			b.inflight.Go(func() {
				defer b.activeUpdates.Delete(chatID)
				defer func() { <-b.sem }()
				if err := b.processJob(ctx, job, update); err != nil && !errors.Is(err, context.Canceled) {
					logger.Error().Err(err).Msg("process Telegram command")
				}
			})
		}

		if err := b.db.PruneUpdates(ctx); err != nil && ctx.Err() == nil {
			logger.Error().Err(err).Msg("purge expired Telegram commands")
		}
		sleepCtx(ctx, time.Second)
	}
}

func updateChatID(update telego.Update) int64 {
	switch {
	case update.Message != nil:
		return update.Message.Chat.ID
	case update.MyChatMember != nil:
		return update.MyChatMember.Chat.ID
	case update.CallbackQuery != nil:
		if update.CallbackQuery.Message != nil {
			return update.CallbackQuery.Message.GetChat().ID
		}
		return update.CallbackQuery.From.ID
	default:
		return 0
	}
}

func writeHeartbeat() error {
	file, err := os.CreateTemp("/tmp", "telegram-summarize-heartbeat-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), heartbeatPath)
}

func (b *Bot) processJob(ctx context.Context, job db.UpdateJob, update telego.Update) error {
	pending, err := b.db.UpdatePending(ctx, job.ID)
	if err != nil || !pending {
		return err
	}
	run := &commandRun{id: job.ID}
	b.dispatchUpdate(context.WithValue(ctx, commandKey{}, run), update)
	if ctx.Err() != nil || run.saved {
		return ctx.Err()
	}
	if run.retry {
		delay := min(30*time.Second<<min(job.Attempts, 6), 30*time.Minute)
		return b.db.RetryUpdate(ctx, job.ID, time.Now().Add(delay))
	}
	return b.db.FinishUpdate(ctx, job.ID)
}
