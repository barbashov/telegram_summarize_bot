package handlers

import (
	"context"
	"database/sql"
	"path/filepath"
	"telegram_summarize_bot/db"
	"telegram_summarize_bot/summarizer"
	"testing"
	"time"

	"github.com/mymmrac/telego"
)

type failingPersistencePoller struct {
	*fakeTelegram
	offsets []int
	stop    context.CancelFunc
}

func (tg *failingPersistencePoller) GetUpdates(_ context.Context, params *telego.GetUpdatesParams) ([]telego.Update, error) {
	tg.offsets = append(tg.offsets, params.Offset)
	if len(tg.offsets) > 1 {
		tg.stop()
		return nil, nil
	}
	return []telego.Update{{UpdateID: 123, Message: &telego.Message{
		MessageID: 5, From: &telego.User{ID: 7}, Chat: telego.Chat{ID: 42, Type: "group"}, Text: "test",
	}}}, nil
}

func TestPollDoesNotAcknowledgeFailedPersistence(t *testing.T) {
	b, store, fake := newTestBot(t, &fakeSummarizer{})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	poller := &failingPersistencePoller{fakeTelegram: fake, stop: stop}
	b.telegram = poller
	if err := b.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if len(poller.offsets) != 2 || poller.offsets[1] != 0 {
		t.Fatalf("failed update was acknowledged: %v", poller.offsets)
	}
}

func TestQueuedEditsRespectVersion(t *testing.T) {
	b, store, _ := newTestBot(t, &fakeSummarizer{})
	t.Cleanup(func() { _ = store.Close() })
	update := telego.Update{UpdateID: 1, Message: &telego.Message{
		MessageID: 5, From: &telego.User{ID: 7}, Chat: telego.Chat{ID: 42, Type: "group"}, Text: "original",
	}}
	if err := b.queueUpdate(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	edit := *update.Message
	edit.EditDate, edit.Text = 12345, "new"
	if err := b.queueUpdate(t.Context(), telego.Update{UpdateID: 3, EditedMessage: &edit}); err != nil {
		t.Fatal(err)
	}
	edit.Text = "old"
	if err := b.queueUpdate(t.Context(), telego.Update{UpdateID: 2, EditedMessage: &edit}); err != nil {
		t.Fatal(err)
	}
	msg, err := store.GetMessageByTgID(t.Context(), 42, 5)
	if err != nil || msg == nil || msg.Text != "new" {
		t.Fatalf("stored message=%v err=%v", msg, err)
	}
}

func TestJobSurvivesFailedDeliveryInsert(t *testing.T) {
	ctx := t.Context()
	sum := &fakeSummarizer{summary: &summarizer.StructuredSummary{TLDR: "готово"}}
	b, old, _ := newTestBot(t, sum)
	defer func() { _ = old.Close() }()
	path := filepath.Join(t.TempDir(), "store.db")
	s, err := db.New(path, b.metrics)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	b.db = s
	if err = s.AddAllowedGroup(ctx, 42, 1); err != nil {
		t.Fatal(err)
	}
	if err = s.AddMessage(ctx, &db.Message{GroupID: 42, TgMessageID: 2, Timestamp: time.Now(), Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	c, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err = c.Exec("CREATE TRIGGER stop_save BEFORE INSERT ON summary_deliveries BEGIN SELECT RAISE(ABORT,'simulated save failure'); END;"); err != nil {
		t.Fatal(err)
	}
	u := summarizeUpdate()
	u.UpdateID = 99
	if err = b.queueUpdate(ctx, u); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.PendingUpdates(ctx, 1)
	if err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	if err = b.processJob(ctx, jobs[0], u); err != nil {
		t.Fatal(err)
	}
	q, err := s.QueueStats(ctx)
	if err != nil || q.Commands != 1 || q.Deliveries != 0 || sum.calls != 1 {
		t.Fatal(q, err, sum.calls)
	}
	if pending, err := s.UpdatePending(ctx, 99); err != nil || pending {
		t.Fatal("missing backoff", err)
	}
	if _, err = c.Exec("DROP TRIGGER stop_save"); err != nil {
		t.Fatal(err)
	}
	if err = s.RetryUpdate(ctx, 99, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = b.processJob(ctx, jobs[0], u); err != nil {
		t.Fatal(err)
	}
	q, err = s.QueueStats(ctx)
	if err != nil || q.Commands != 0 || q.Delivered != 1 {
		t.Fatal(q, err)
	}
}
