package agentlog

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJournalRecordSnapshot(t *testing.T) {
	j := NewJournal(0)
	first := j.Record("orch", KindTurnStart, map[string]string{"task": "t1"})
	second := j.Record("worker", KindToolCall, map[string]string{"tool": "echo"})
	if first.Seq != 1 || second.Seq != 2 {
		t.Errorf("sequence = %d, %d, want 1, 2", first.Seq, second.Seq)
	}
	if first.Slot != "orch" || first.Kind != KindTurnStart {
		t.Errorf("event = %+v", first)
	}
	if first.Time.IsZero() {
		t.Error("event has no timestamp")
	}
	events := j.Snapshot()
	if len(events) != 2 || events[0].Seq != 1 || events[1].Seq != 2 {
		t.Errorf("Snapshot() = %+v", events)
	}
	// The snapshot is a copy: changing it must not touch the journal.
	events[0].Kind = "podмена"
	if j.Snapshot()[0].Kind != KindTurnStart {
		t.Error("Snapshot() exposed the journal storage")
	}
}

func TestJournalRingBounds(t *testing.T) {
	j := NewJournal(2)
	for i := 0; i < 5; i++ {
		j.Record("slot", KindTurnStart, nil)
	}
	events := j.Snapshot()
	if len(events) != 2 {
		t.Fatalf("Snapshot() holds %d events, want the 2 newest", len(events))
	}
	if events[0].Seq != 4 || events[1].Seq != 5 {
		t.Errorf("kept sequence %d, %d, want the newest 4, 5", events[0].Seq, events[1].Seq)
	}
}

func TestJournalNilSafe(t *testing.T) {
	var j *Journal
	j.Record("slot", KindTurnStart, nil)
	if got := j.Snapshot(); got != nil {
		t.Errorf("nil journal snapshot = %+v", got)
	}
	if got := j.Dropped(); got != 0 {
		t.Errorf("nil journal dropped = %d", got)
	}
	sub := j.Subscribe()
	if sub != nil {
		t.Error("nil journal returned a subscription")
	}
	sub.Unsubscribe() // must not panic
}

func TestSubscription(t *testing.T) {
	j := NewJournal(0)
	sub := j.Subscribe()
	defer sub.Unsubscribe()
	ev := j.Record("slot", KindTurnStart, nil)
	select {
	case got := <-sub.C():
		if got.Seq != ev.Seq || got.Kind != KindTurnStart {
			t.Errorf("received %+v, want the recorded event", got)
		}
	default:
		t.Error("subscriber received nothing")
	}
	// Unsubscribing stops the delivery and closes the channel.
	sub.Unsubscribe()
	sub.Unsubscribe() // twice is safe
	if _, open := <-sub.C(); open {
		t.Error("channel still open after Unsubscribe")
	}
	// The journal keeps recording for everyone else.
	before := len(j.Snapshot())
	j.Record("slot", KindTurnStart, nil)
	if after := len(j.Snapshot()); after != before+1 {
		t.Errorf("journal holds %d events after unsubscribe, want %d", after, before+1)
	}
}

func TestSubscriptionDropsWhenSlow(t *testing.T) {
	j := NewJournal(0)
	sub := j.Subscribe()
	defer sub.Unsubscribe()
	// Fill the subscriber buffer without reading, then record one more event.
	for i := 0; i < subBuffer; i++ {
		j.Record("slot", KindTurnStart, nil)
	}
	j.Record("slot", KindToolCall, nil)
	if j.Dropped() != 1 {
		t.Errorf("dropped = %d, want 1", j.Dropped())
	}
	// The journal itself keeps every event.
	if len(j.Snapshot()) != subBuffer+1 {
		t.Errorf("journal holds %d events", len(j.Snapshot()))
	}
}

func TestConcurrentRecord(t *testing.T) {
	j := NewJournal(0)
	var group sync.WaitGroup
	for slot := 0; slot < 4; slot++ {
		group.Add(1)
		go func(name string) {
			defer group.Done()
			for i := 0; i < 50; i++ {
				j.Record(name, KindTokensUsed, nil)
			}
		}(string(rune('a' + slot)))
	}
	group.Wait()
	if got := len(j.Snapshot()); got != 200 {
		t.Errorf("journal holds %d events, want 200", got)
	}
}

func TestJournalSink(t *testing.T) {
	j := NewJournal(0)
	var got []Event
	var mu sync.Mutex
	j.SetSink(func(ev Event) {
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
	})
	first := j.Record("orch", KindTurnStart, nil)
	second := j.Record("worker", KindToolCall, nil)
	if len(got) != 2 || got[0].Seq != first.Seq || got[1].Seq != second.Seq {
		t.Errorf("sink received %+v", got)
	}
	// Installing nil removes the sink; recording keeps working.
	j.SetSink(nil)
	j.Record("orch", KindTaskDone, nil)
	if len(got) != 2 {
		t.Errorf("the sink kept firing after removal: %+v", got)
	}
}

func TestJournalLoad(t *testing.T) {
	j := NewJournal(0)
	saved := []Event{
		{Seq: 10, Time: time.Now(), Slot: "orch", Kind: KindTurnStart},
		{Seq: 11, Time: time.Now(), Slot: "worker", Kind: KindToolCall},
	}
	j.Load(saved)
	events := j.Snapshot()
	if len(events) != 2 || events[0].Seq != 10 || events[1].Seq != 11 {
		t.Fatalf("after Load: %+v", events)
	}
	// New events continue the numbering after the last restored one.
	next := j.Record("orch", KindTaskDone, nil)
	if next.Seq != 12 {
		t.Errorf("next seq = %d, want 12", next.Seq)
	}
	// The ring bound holds over the restored events too.
	small := NewJournal(2)
	small.Load([]Event{{Seq: 1}, {Seq: 2}, {Seq: 3}})
	if kept := small.Snapshot(); len(kept) != 2 || kept[0].Seq != 2 {
		t.Errorf("Load broke the ring bound: %+v", kept)
	}
	// An empty load and a nil journal are safe.
	j.Load(nil)
	var nilJournal *Journal
	nilJournal.Load(saved) // must not panic
}

func TestFormat(t *testing.T) {
	if Format(nil) != "" {
		t.Error("empty journal rendered non-empty")
	}
	j := NewJournal(0)
	j.Record("worker", KindToolCall, map[string]string{"tool": "echo", "note": "первая\nвторая"})
	out := Format(j.Snapshot())
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("Format() = %q", out)
	}
	// Payload keys are sorted, and newlines inside values are flattened.
	for _, want := range []string{"#1", "worker", KindToolCall, "tool=echo", "note=первая вторая"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("line %q misses %q", lines[0], want)
		}
	}
}
