package uiserver

import (
	"encoding/json"
	"net/http"
	"testing"
)

// journalPayload is the decoded body of GET /api/journal.
type journalPayload struct {
	Slot   string `json:"slot"`
	Events []struct {
		Seq  int64             `json:"seq"`
		Slot string            `json:"slot"`
		Kind string            `json:"kind"`
		Data map[string]string `json:"payload"`
	} `json:"events"`
}

// TestJournalBySlot records events of two roles and checks that the endpoint
// answers only the events of the asked slot, oldest first.
func TestJournalBySlot(t *testing.T) {
	f := newFixture(t, nil, nil)
	f.journal.Record("оркестратор", "turn_start", map[string]string{"task": "t1"})
	f.journal.Record("кодер", "tool_call", map[string]string{"tool": "read_file"})
	f.journal.Record("кодер", "tool_result", map[string]string{"tool": "read_file"})
	f.journal.Record("оркестратор", "task_done", map[string]string{"task": "t1"})

	status, body := f.get(t, "/api/journal?slot=кодер")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var got journalPayload
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Slot != "кодер" {
		t.Errorf("slot = %q", got.Slot)
	}
	if len(got.Events) != 2 {
		t.Fatalf("events = %d, want the two of the role: %s", len(got.Events), body)
	}
	// Oldest first, and every event belongs to the asked role.
	if got.Events[0].Kind != "tool_call" || got.Events[1].Kind != "tool_result" {
		t.Errorf("order = %q then %q", got.Events[0].Kind, got.Events[1].Kind)
	}
	for _, ev := range got.Events {
		if ev.Slot != "кодер" {
			t.Errorf("foreign event: %+v", ev)
		}
	}
	if got.Events[0].Data["tool"] != "read_file" {
		t.Errorf("the payload is lost: %+v", got.Events[0].Data)
	}

	// Without a slot the whole run answers.
	status, body = f.get(t, "/api/journal")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Events) != 4 {
		t.Errorf("events = %d, want all four", len(got.Events))
	}
	if got.Slot != "" {
		t.Errorf("slot = %q, want empty", got.Slot)
	}
}

// TestJournalLimit checks that the limit keeps only the newest events and that
// a broken limit is refused.
func TestJournalLimit(t *testing.T) {
	f := newFixture(t, nil, nil)
	for i := 0; i < 5; i++ {
		f.journal.Record("кодер", "turn_start", map[string]string{"task": "t"})
	}

	status, body := f.get(t, "/api/journal?slot=кодер&limit=2")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var got journalPayload
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(got.Events))
	}
	// The newest ones survive, still in order.
	if got.Events[0].Seq >= got.Events[1].Seq {
		t.Errorf("order = %d then %d", got.Events[0].Seq, got.Events[1].Seq)
	}
	if got.Events[1].Seq != 5 {
		t.Errorf("newest seq = %d, want 5", got.Events[1].Seq)
	}

	for _, bad := range []string{"limit=0", "limit=-1", "limit=много"} {
		if status, _ := f.get(t, "/api/journal?"+bad); status != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", bad, status)
		}
	}
}

// TestJournalGuarded checks the endpoint behind the session token guard.
func TestJournalGuarded(t *testing.T) {
	f := newFixture(t, nil, nil)
	resp, err := f.http.Client().Get(f.http.URL + "/api/journal")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status without a token = %d, want 401", resp.StatusCode)
	}
}
