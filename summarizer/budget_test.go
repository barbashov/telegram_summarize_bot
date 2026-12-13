package summarizer

import (
	"strings"
	"telegram_summarize_bot/db"
	"testing"
)

func TestFitBatchKeepsWholeMessages(t *testing.T) {
	s := (&Summarizer{}).WithContextWindow(6000)
	m := []db.Message{{ID: 1, Text: strings.Repeat("я", 2000)}, {ID: 2, Text: strings.Repeat("ф", 3000)}}
	if got := s.fitBatch(m, 5, "", nil); len(got) != 1 || got[0].Text != m[0].Text {
		t.Fatal(len(got))
	}
	if got := s.fitBatch(m, 5, "", map[int64][]string{1: {strings.Repeat("x", 5000)}}); len(got) != 0 {
		t.Fatal(len(got))
	}
}
