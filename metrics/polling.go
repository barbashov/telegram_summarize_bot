package metrics

import (
	"fmt"
	"time"
)

// Polling tracks API availability separately from durable ingestion. The loop
// watchdog is independent so a DNS outage cannot cause a restart storm.
type Polling struct {
	LastSuccess, LastWrite, FailedSince time.Time
	LastOutage                          time.Duration
	Failures, Consecutive, WriteErrors  int
}

func (m *Metrics) ObservePoll(now time.Time, success bool) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := &m.poll
	if !success {
		if p.Consecutive == 0 {
			p.FailedSince = now
		}
		p.Consecutive++
		p.Failures++
		return 0
	}
	p.LastSuccess = now
	if p.Consecutive == 0 {
		return 0
	}
	p.LastOutage = now.Sub(p.FailedSince)
	p.FailedSince = time.Time{}
	p.Consecutive = 0
	return p.LastOutage
}

func (m *Metrics) ObserveWrite(now time.Time, success bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if success {
		m.poll.LastWrite = now
	} else {
		m.poll.WriteErrors++
	}
}

func (m *Metrics) Polling() Polling {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.poll
}

func (p Polling) Report(now time.Time) string {
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return "ещё не было"
		}
		return t.UTC().Format("02.01 15:04:05 UTC")
	}
	s := fmt.Sprintf("📡 Получение обновлений с запуска\nПоследний успех: %s\nОшибок API: %d, подряд: %d\nПоследняя запись: %s, ошибок записи: %d", stamp(p.LastSuccess), p.Failures, p.Consecutive, stamp(p.LastWrite), p.WriteErrors)
	if p.Consecutive > 0 {
		s += fmt.Sprintf("\n⚠️ Нет связи уже %s", now.Sub(p.FailedSince).Round(time.Second))
	} else if p.LastOutage > 0 {
		s += fmt.Sprintf("\nПоследний сбой: %s", p.LastOutage.Round(time.Second))
	}
	return s
}
