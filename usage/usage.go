// Package usage builds the /usage report: persisted token-usage history plus
// the Codex account quota, shared by the admin command and the CLI.
package usage

import (
	"context"

	"time"

	"telegram_summarize_bot/db"
	"telegram_summarize_bot/logger"
	"telegram_summarize_bot/provider"
)

// Store is the read side of token-usage aggregation (satisfied by *db.DB).
type Store interface {
	SumTokenUsageSince(ctx context.Context, since time.Time) (db.TokenUsageTotals, error)
	TokenUsageByModelSince(ctx context.Context, since time.Time) ([]db.TokenUsageGroup, error)
	TokenUsageByOperationSince(ctx context.Context, since time.Time) ([]db.TokenUsageGroup, error)
	LatestPromptTokens(ctx context.Context) (model string, promptTokens int, err error)
}

// Window is one labeled time window with its aggregate totals.
type Window struct {
	Label  string
	Totals db.TokenUsageTotals
}

// Report is the fully-aggregated /usage view, ready to Format.
type Report struct {
	Windows      []Window // today, 7d, 30d
	ByModel      []db.TokenUsageGroup
	ByOperation  []db.TokenUsageGroup
	ContextModel string
	ContextUsed  int
	ContextMax   int // 0 => unknown, context line omitted
	Quota        QuotaResult
	// StoreErr marks that at least one store query failed, so the report may
	// be incomplete — a locked DB must not render as a confident "no data".
	StoreErr bool
}

// breakdownWindow is the lookback used for the per-model / per-operation tables.
const breakdownDays = 30

// Build aggregates token usage from the store. model is the configured model
// (fallback for the context line); contextOverride (>0) forces the context-window
// denominator. quota is the already-resolved Codex quota (zero value if none).
func Build(ctx context.Context, src Store, model string, contextOverride int, quota QuotaResult) Report {
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	windows := []struct {
		label string
		since time.Time
	}{
		{"Сегодня", midnight},
		{"7 дней", now.AddDate(0, 0, -7)},
		{"30 дней", now.AddDate(0, 0, -30)},
	}

	var r Report
	noteErr := func(what string, err error) {
		if err != nil {
			logger.Error().Err(err).Str("query", what).Msg("usage report: store query failed")
			r.StoreErr = true
		}
	}
	for _, w := range windows {
		totals, err := src.SumTokenUsageSince(ctx, w.since)
		noteErr("sum_"+w.label, err)
		r.Windows = append(r.Windows, Window{Label: w.label, Totals: totals})
	}

	breakdownSince := now.AddDate(0, 0, -breakdownDays)
	var err error
	r.ByModel, err = src.TokenUsageByModelSince(ctx, breakdownSince)
	noteErr("by_model", err)
	r.ByOperation, err = src.TokenUsageByOperationSince(ctx, breakdownSince)
	noteErr("by_operation", err)

	latestModel, prompt, err := src.LatestPromptTokens(ctx)
	noteErr("latest_prompt", err)
	if latestModel == "" {
		latestModel = model
	}
	r.ContextModel = latestModel
	r.ContextUsed = prompt
	if contextOverride > 0 {
		r.ContextMax = contextOverride
	} else {
		r.ContextMax = provider.ModelContextWindow(latestModel)
	}

	r.Quota = quota
	return r
}

// FormatModel returns the configured model name for display headers.
func (r Report) hasData() bool {
	for _, w := range r.Windows {
		if w.Totals.Calls > 0 {
			return true
		}
	}
	return r.Quota.Snapshot != nil
}

// UseCodexContext replaces public API estimates with the account catalog size.
func (r *Report) UseCodexContext(ctx context.Context, client provider.LLMClient, override int) {
	if override > 0 || r.ContextUsed <= 0 {
		return
	}
	store := provider.CodexStoreOf(client)
	if store != nil {
		r.ContextMax = store.ModelContext(ctx, r.ContextModel)
	}
}
