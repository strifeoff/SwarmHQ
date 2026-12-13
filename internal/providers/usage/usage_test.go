package usage

import (
	"strings"
	"sync"
	"testing"
)

func TestTrackerAggregates(t *testing.T) {
	tracker := NewTracker()
	tracker.Record("lan", "qwen3", 10, 4)
	tracker.Record("lan", "qwen3", 6, 2)
	tracker.Record("cloud", "gpt-5", 100, 50)
	entries := tracker.Snapshot()
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	// Sorted by provider, then model.
	if entries[0].Provider != "cloud" || entries[1].Provider != "lan" {
		t.Fatalf("order = %+v", entries)
	}
	lan := entries[1]
	if lan.Requests != 2 || lan.PromptTokens != 16 || lan.CompletionTokens != 6 {
		t.Errorf("lan/qwen3 = %+v", lan)
	}
	if lan.CostKnown {
		t.Error("cost is known without configured prices")
	}
}

func TestTrackerPricing(t *testing.T) {
	tracker := NewTracker()
	tracker.SetPricing("lan", 2, 8)
	tracker.Record("lan", "qwen3", 1000000, 500000)
	tracker.Record("lan", "qwen3", 1000000, 500000)
	entries := tracker.Snapshot()
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	want := 12.0 // two requests of 1M prompt and 0.5M completion tokens at 2 and 8
	e := entries[0]
	if !e.CostKnown || e.Cost != want {
		t.Errorf("cost = %v (known %v), want %v", e.Cost, e.CostKnown, want)
	}
	// A provider configured with zero prices still shows no cost.
	tracker.SetPricing("lan", 0, 0)
	if got := tracker.Snapshot()[0]; got.CostKnown {
		t.Error("zero prices must not produce a cost")
	}
}

func TestFormat(t *testing.T) {
	if got := Format(nil); got != "" {
		t.Errorf("Format(nil) = %q", got)
	}
	tracker := NewTracker()
	tracker.SetPricing("cloud", 1, 2)
	tracker.Record("cloud", "gpt-5", 1000, 500)
	tracker.Record("lan", "qwen3", 10, 4)
	table := Format(tracker.Snapshot())
	for _, want := range []string{"Провайдер", "Модель", "Запросов", "cloud", "gpt-5", "lan", "qwen3", "—", "0.0020"} {
		if !strings.Contains(table, want) {
			t.Errorf("missing %q in table:\n%s", want, table)
		}
	}
}

func TestNilTracker(t *testing.T) {
	var tracker *Tracker
	tracker.Record("lan", "m", 1, 1)
	tracker.SetPricing("lan", 1, 1)
	if got := tracker.Snapshot(); got != nil {
		t.Errorf("nil tracker snapshot = %+v", got)
	}
}

func TestConcurrentRecord(t *testing.T) {
	tracker := NewTracker()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				tracker.Record("lan", "qwen3", 2, 1)
			}
		}()
	}
	wg.Wait()
	entries := tracker.Snapshot()
	if len(entries) != 1 || entries[0].Requests != 400 || entries[0].PromptTokens != 800 {
		t.Errorf("entries = %+v", entries)
	}
}
