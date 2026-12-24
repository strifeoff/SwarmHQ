// Package usage accounts the tokens spent on model requests, aggregates them
// by provider and model, estimates the cost from configured prices, and
// formats the accounting table for the CLI.
package usage

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
)

// Entry is the aggregated accounting of one model of one provider.
type Entry struct {
	Provider         string
	Model            string
	Requests         int
	PromptTokens     int
	CompletionTokens int
	// Cost is the estimated price of the tokens; it is only meaningful when
	// CostKnown is true, which requires prices in the provider configuration.
	Cost      float64
	CostKnown bool
}

type key struct {
	provider string
	model    string
}

// Tracker aggregates token usage. It is safe for concurrent use, and the nil
// *Tracker is safe to use and records nothing.
type Tracker struct {
	mu      sync.Mutex
	rows    map[key]*Entry
	pricing map[string][2]float64
}

// NewTracker returns an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{rows: make(map[key]*Entry), pricing: make(map[string][2]float64)}
}

// SetPricing records the prices per one million tokens of one provider. Zero
// means unknown, and a provider without prices simply shows no cost.
func (t *Tracker) SetPricing(provider string, inputPer1M, outputPer1M float64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pricing[provider] = [2]float64{inputPer1M, outputPer1M}
}

// Record adds the tokens of one request to the accounting of a model.
func (t *Tracker) Record(provider, model string, promptTokens, completionTokens int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	k := key{provider: provider, model: model}
	entry := t.rows[k]
	if entry == nil {
		entry = &Entry{Provider: provider, Model: model}
		t.rows[k] = entry
	}
	entry.Requests++
	entry.PromptTokens += promptTokens
	entry.CompletionTokens += completionTokens
}

// Snapshot returns the accounting of every recorded model, sorted by provider
// and model, with the estimated cost filled in from the configured prices.
func (t *Tracker) Snapshot() []Entry {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	entries := make([]Entry, 0, len(t.rows))
	for k, entry := range t.rows {
		snapshot := *entry
		if prices, ok := t.pricing[k.provider]; ok && (prices[0] > 0 || prices[1] > 0) {
			snapshot.Cost = float64(entry.PromptTokens)/1e6*prices[0] + float64(entry.CompletionTokens)/1e6*prices[1]
			snapshot.CostKnown = true
		}
		entries = append(entries, snapshot)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Provider != entries[j].Provider {
			return entries[i].Provider < entries[j].Provider
		}
		return entries[i].Model < entries[j].Model
	})
	return entries
}

// Format renders the accounting as an aligned table with Russian headers. An
// empty accounting renders as an empty string.
func Format(entries []Entry) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "Провайдер\tМодель\tЗапросов\tPrompt\tCompletion\tСтоимость")
	for _, e := range entries {
		cost := "—"
		if e.CostKnown {
			cost = fmt.Sprintf("%.4f", e.Cost)
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\t%s\n", e.Provider, e.Model, e.Requests, e.PromptTokens, e.CompletionTokens, cost)
	}
	_ = w.Flush()
	return b.String()
}
