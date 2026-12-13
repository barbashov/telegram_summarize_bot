package admin

import (
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestStatusIncludesQueueAndPollHealth(t *testing.T) {
	a, s, _ := newTestAdmin(t)
	defer func() { _ = s.Close() }()
	a.metrics.ObservePoll(time.Now(), false)
	if err := s.QueueUpdate(t.Context(), 1, 123, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	a.metrics.RecordError("test", strings.Repeat("😀", 3000))
	a.handleStatus(t.Context(), 999)
	text := a.telegram.(*fakeTelegram).sentTexts[0]
	if !strings.Contains(text, "Незавершённых команд: 1") || !strings.Contains(text, "Ошибок API: 1") || strings.Contains(text, "�") || len(utf16.Encode([]rune(text))) > 4096 {
		t.Fatal("missing or malformed report")
	}
}
