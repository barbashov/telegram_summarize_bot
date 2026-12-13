package metrics

import (
	"strings"
	"testing"
	"time"
)

func TestPollingRecovery(t *testing.T) {
	m := New()
	now := time.Now()
	m.ObservePoll(now, false)
	m.ObservePoll(now.Add(time.Minute), false)
	if p := m.Polling(); p.Consecutive != 2 || !strings.Contains(p.Report(now.Add(2*time.Minute)), "2m0s") {
		t.Fatal(p)
	}
	if m.ObservePoll(now.Add(4*time.Minute), true) != 4*time.Minute {
		t.Fatal("wrong duration")
	}
	m.ObserveWrite(now, false)
	m.ObserveWrite(now, true)
	if p := m.Polling(); p.Consecutive != 0 || p.Failures != 2 || p.WriteErrors != 1 || !p.LastWrite.Equal(now) {
		t.Fatal(p)
	}
}
