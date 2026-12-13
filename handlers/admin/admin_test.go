package admin

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mymmrac/telego"
	"telegram_summarize_bot/config"
	"telegram_summarize_bot/db"
	"telegram_summarize_bot/metrics"
)

type fakeDeps struct {
	sentTexts     []string
	formattedText []string
	editTexts     []string
	nextID        int64
}

func (f *fakeDeps) SendMessage(_ context.Context, chatID int64, text string) int64 {
	f.sentTexts = append(f.sentTexts, text)
	f.nextID++
	return f.nextID
}

func (f *fakeDeps) SendFormatted(_ context.Context, chatID int64, text string) {
	f.formattedText = append(f.formattedText, text)
}

func (f *fakeDeps) EditMessage(_ context.Context, chatID, messageID int64, text string) error {
	f.editTexts = append(f.editTexts, text)
	return nil
}

func (f *fakeDeps) EditWithRetry(_ context.Context, chatID, msgID int64, text string) {
	f.editTexts = append(f.editTexts, text)
}

func (f *fakeDeps) DeliverSummary(_ context.Context, chatID, msgID int64, text string) bool {
	f.editTexts = append(f.editTexts, text)
	return true
}

type fakeTelegram struct {
	sentTexts []string
	nextID    int
}

func (f *fakeTelegram) SendMessage(_ context.Context, params *telego.SendMessageParams) (*telego.Message, error) {
	f.sentTexts = append(f.sentTexts, params.Text)
	f.nextID++
	return &telego.Message{MessageID: f.nextID}, nil
}

func (f *fakeTelegram) AnswerCallbackQuery(_ context.Context, _ *telego.AnswerCallbackQueryParams) error {
	return nil
}

type fakeSummarizer struct {
	summary string
	err     error
}

func (f *fakeSummarizer) SummarizeURL(_ context.Context, _, _, _ string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.summary, nil
}

func newTestAdmin(t *testing.T) (*Admin, *db.DB, *fakeDeps) {
	t.Helper()

	database, err := db.New(filepath.Join(t.TempDir(), "bot.db"), metrics.New())
	if err != nil {
		t.Fatalf("db.New error: %v", err)
	}

	deps := &fakeDeps{}
	tg := &fakeTelegram{}
	cfg := &config.Config{
		AdminUserIDs: []int64{999},
		Model:        "test-model",
	}

	a := New(deps, database, metrics.New(), cfg, &fakeSummarizer{}, &fakeRateLimiter{}, tg, nil)
	return a, database, deps
}

type fakeRateLimiter struct {
	allowed bool
}

func (f *fakeRateLimiter) Release(_ int64, _ time.Time)        {}
func (f *fakeRateLimiter) Allow(_ int64) (bool, time.Time)     { return f.allowed, time.Now() }
func (f *fakeRateLimiter) RemainingTime(_ int64) time.Duration { return 30 * time.Second }

func TestHandle_Help(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "/help",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	handled := a.Handle(context.Background(), update)
	if !handled {
		t.Fatal("expected /help to be handled")
	}
	if len(deps.formattedText) != 1 {
		t.Fatalf("expected 1 formatted message, got %d", len(deps.formattedText))
	}
	if !strings.Contains(deps.formattedText[0], "Команды администратора") {
		t.Fatalf("expected admin help, got: %q", deps.formattedText[0])
	}
}

func TestHandle_Reset(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "/reset",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	handled := a.Handle(context.Background(), update)
	if !handled {
		t.Fatal("expected /reset to be handled")
	}
	if len(deps.sentTexts) != 1 || deps.sentTexts[0] != "Метрики сброшены." {
		t.Fatalf("expected reset confirmation, got: %v", deps.sentTexts)
	}
}

func TestHandle_Status(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "/status",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	handled := a.Handle(context.Background(), update)
	if !handled {
		t.Fatal("expected /status to be handled")
	}
	// Status sends via Telegram directly (with inline keyboard).
	_ = deps // deps won't capture the status message since it goes through telegram
}

func TestHandle_GroupsEmpty(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "/groups",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	handled := a.Handle(context.Background(), update)
	if !handled {
		t.Fatal("expected /groups to be handled")
	}
	if len(deps.sentTexts) != 1 || !strings.Contains(deps.sentTexts[0], "Нет известных групп") {
		t.Fatalf("expected empty groups message, got: %v", deps.sentTexts)
	}
}

func TestHandle_GroupsAddRemove(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	ctx := context.Background()

	// Add a known group first so it has a title.
	if err := database.UpsertKnownGroup(ctx, -100123, "Test Group", "testgroup"); err != nil {
		t.Fatalf("UpsertKnownGroup error: %v", err)
	}

	// Add the group.
	update := telego.Update{
		Message: &telego.Message{
			Text: "/groups add -100123",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}
	a.Handle(ctx, update)

	if len(deps.sentTexts) != 1 || !strings.Contains(deps.sentTexts[0], "добавлена") {
		t.Fatalf("expected add confirmation, got: %v", deps.sentTexts)
	}

	// Verify allowed.
	allowed, err := database.IsGroupAllowed(ctx, -100123)
	if err != nil {
		t.Fatalf("IsGroupAllowed error: %v", err)
	}
	if !allowed {
		t.Fatal("expected group to be allowed")
	}

	// Remove the group.
	deps.sentTexts = nil
	update.Message.Text = "/groups remove -100123"
	a.Handle(ctx, update)

	if len(deps.sentTexts) != 1 || !strings.Contains(deps.sentTexts[0], "удалена") {
		t.Fatalf("expected remove confirmation, got: %v", deps.sentTexts)
	}

	allowed, _ = database.IsGroupAllowed(ctx, -100123)
	if allowed {
		t.Fatal("expected group to be removed")
	}
}

// TestHandle_GroupsRemoveEmptyTitle verifies that a known group whose title is
// empty can still be removed: the "not known" check uses an explicit found flag,
// not an empty-title sentinel (Fix 7).
func TestHandle_GroupsRemoveEmptyTitle(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	ctx := context.Background()

	// Known group with an empty title (legitimate — title not yet resolved).
	if err := database.UpsertKnownGroup(ctx, -100456, "", ""); err != nil {
		t.Fatalf("UpsertKnownGroup error: %v", err)
	}
	if err := database.AddAllowedGroup(ctx, -100456, 999); err != nil {
		t.Fatalf("AddAllowedGroup error: %v", err)
	}

	a.Handle(ctx, telego.Update{
		Message: &telego.Message{
			Text: "/groups remove -100456",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	})

	if len(deps.sentTexts) != 1 || !strings.Contains(deps.sentTexts[0], "удалена") {
		t.Fatalf("expected remove confirmation for empty-title group, got: %v", deps.sentTexts)
	}
	// The display should fall back to the ID, not show as missing.
	if !strings.Contains(deps.sentTexts[0], "-100456") {
		t.Fatalf("expected ID fallback in confirmation, got: %v", deps.sentTexts)
	}

	allowed, err := database.IsGroupAllowed(ctx, -100456)
	if err != nil {
		t.Fatalf("IsGroupAllowed error: %v", err)
	}
	if allowed {
		t.Fatal("expected group to be removed")
	}
}

func TestHandle_UnknownCommand(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "random text",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	handled := a.Handle(context.Background(), update)
	if !handled {
		t.Fatal("expected unknown command to be handled (shows help)")
	}
	// Should show admin help.
	if len(deps.formattedText) != 1 || !strings.Contains(deps.formattedText[0], "Команды администратора") {
		t.Fatalf("expected admin help for unknown command, got: %v", deps.formattedText)
	}
}

func TestHandle_EmptyMessage(t *testing.T) {
	a, database, _ := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	// Nil message should return false.
	handled := a.Handle(context.Background(), telego.Update{})
	if handled {
		t.Fatal("expected nil message to return false")
	}
}

func TestHandle_EmptyText(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	handled := a.Handle(context.Background(), update)
	if !handled {
		t.Fatal("expected empty text to be handled (shows help)")
	}
	if len(deps.formattedText) != 1 {
		t.Fatalf("expected help message, got: %v", deps.formattedText)
	}
}

func TestHandleCallbackQuery_ValidMetric(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	cq := &telego.CallbackQuery{
		ID:   "123",
		From: telego.User{ID: 999},
		Data: "lat:llm_cluster",
		Message: &telego.InaccessibleMessage{
			Chat: telego.Chat{ID: 999},
		},
	}

	a.HandleCallbackQuery(context.Background(), cq)

	if len(deps.sentTexts) != 1 {
		t.Fatalf("expected 1 message, got %d", len(deps.sentTexts))
	}
}

func TestHandleCallbackQuery_InvalidMetric(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	cq := &telego.CallbackQuery{
		ID:   "123",
		From: telego.User{ID: 999},
		Data: "lat:invalid_metric",
	}

	a.HandleCallbackQuery(context.Background(), cq)

	if len(deps.sentTexts) != 0 {
		t.Fatalf("expected no messages for invalid metric, got: %v", deps.sentTexts)
	}
}

func TestHandleCallbackQuery_NonAdmin(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	cq := &telego.CallbackQuery{
		ID:   "123",
		From: telego.User{ID: 123}, // not an admin
		Data: "lat:llm_cluster",
	}

	a.HandleCallbackQuery(context.Background(), cq)

	if len(deps.sentTexts) != 0 {
		t.Fatalf("expected no messages for non-admin, got: %v", deps.sentTexts)
	}
}

func TestExtractURL(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		entities []telego.MessageEntity
		want     string
	}{
		{
			name:     "url entity",
			text:     "check https://example.com please",
			entities: []telego.MessageEntity{{Type: "url", Offset: 6, Length: 19}},
			want:     "https://example.com",
		},
		{
			name:     "text_link entity",
			text:     "click here",
			entities: []telego.MessageEntity{{Type: "text_link", URL: "https://example.com"}},
			want:     "https://example.com",
		},
		{
			name:     "no url",
			text:     "no links here",
			entities: nil,
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractURL(tt.text, tt.entities)
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHandle_GroupsAddInvalidID(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "/groups add notanumber",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	a.Handle(context.Background(), update)

	if len(deps.sentTexts) != 1 || deps.sentTexts[0] != "Неверный ID группы." {
		t.Fatalf("expected invalid ID error, got: %v", deps.sentTexts)
	}
}

func TestHandle_GroupsAddMissingID(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	update := telego.Update{
		Message: &telego.Message{
			Text: "/groups add",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}

	a.Handle(context.Background(), update)

	if len(deps.formattedText) != 1 || !strings.Contains(deps.formattedText[0], "Использование") {
		t.Fatalf("expected usage message, got: %v", deps.formattedText)
	}
}

func TestHandle_InstructionsListsAllowedGroups(t *testing.T) {
	a, database, _ := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	ctx := context.Background()
	if err := database.UpsertKnownGroup(ctx, -100123, "Test Group", "testgroup"); err != nil {
		t.Fatalf("UpsertKnownGroup error: %v", err)
	}
	if err := database.AddAllowedGroup(ctx, -100123, 999); err != nil {
		t.Fatalf("AddAllowedGroup error: %v", err)
	}

	update := telego.Update{
		Message: &telego.Message{
			Text: "/instructions",
			Chat: telego.Chat{ID: 999, Type: "private"},
			From: &telego.User{ID: 999},
		},
	}
	a.Handle(ctx, update)

	tg := a.telegram.(*fakeTelegram)
	if len(tg.sentTexts) != 1 || !strings.Contains(tg.sentTexts[0], "Выберите группу") {
		t.Fatalf("expected instructions group selector, got: %v", tg.sentTexts)
	}
}

func TestHandle_InstructionsPendingSaveAndClear(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	ctx := context.Background()
	chat := telego.Chat{ID: 999, Type: "private"}
	user := &telego.User{ID: 999}
	if err := database.AddAllowedGroup(ctx, -100123, 999); err != nil {
		t.Fatalf("AddAllowedGroup error: %v", err)
	}

	a.HandleCallbackQuery(ctx, &telego.CallbackQuery{
		ID:   "edit",
		From: telego.User{ID: 999},
		Data: "inst:edit:-100123",
		Message: &telego.InaccessibleMessage{
			Chat: chat,
		},
	})
	if len(deps.sentTexts) != 1 || !strings.Contains(deps.sentTexts[0], "Ответьте на это сообщение") {
		t.Fatalf("expected edit prompt, got: %v", deps.sentTexts)
	}

	a.Handle(ctx, telego.Update{Message: &telego.Message{
		Text:           "выделяй решения",
		ReplyToMessage: &telego.Message{MessageID: int(deps.nextID)},
		Chat:           chat,
		From:           user,
	}})
	got, err := database.GetGroupSummaryInstructions(ctx, -100123)
	if err != nil {
		t.Fatalf("GetGroupSummaryInstructions error: %v", err)
	}
	if got == nil || got.Instructions != "выделяй решения" {
		t.Fatalf("unexpected saved instructions: %+v", got)
	}

	a.HandleCallbackQuery(ctx, &telego.CallbackQuery{
		ID:   "clear",
		From: telego.User{ID: 999},
		Data: "inst:clear:-100123",
		Message: &telego.InaccessibleMessage{
			Chat: chat,
		},
	})
	got, err = database.GetGroupSummaryInstructions(ctx, -100123)
	if err != nil {
		t.Fatalf("GetGroupSummaryInstructions after clear error: %v", err)
	}
	if got != nil {
		t.Fatalf("expected instructions to be cleared, got %+v", got)
	}
}

func TestHandle_InstructionsCancelAndSlashCommandDoesNotSave(t *testing.T) {
	a, database, deps := newTestAdmin(t)
	defer func() { _ = database.Close() }()

	ctx := context.Background()
	chat := telego.Chat{ID: 999, Type: "private"}
	user := &telego.User{ID: 999}

	a.setPendingInstructions(999, -100123, 1)
	a.Handle(ctx, telego.Update{Message: &telego.Message{
		Text: "/help",
		Chat: chat,
		From: user,
	}})
	got, err := database.GetGroupSummaryInstructions(ctx, -100123)
	if err != nil {
		t.Fatalf("GetGroupSummaryInstructions error: %v", err)
	}
	if got != nil {
		t.Fatalf("slash command should not save instructions, got %+v", got)
	}
	if len(deps.formattedText) == 0 || !strings.Contains(deps.formattedText[0], "Команды администратора") {
		t.Fatalf("expected help command to run, got: %v", deps.formattedText)
	}

	a.Handle(ctx, telego.Update{Message: &telego.Message{
		Text: "/cancel",
		Chat: chat,
		From: user,
	}})
	if _, ok := a.pendingInstructionsGroup(999); ok {
		t.Fatal("expected pending instructions to be canceled")
	}
}

// formatDuration and splitMessage moved/removed: duration formatting is now
// tgutil.FormatDuration (tested in tgutil/format_test.go) and the unused
// splitMessage helper was deleted.
