package uiserver

import (
	"strings"
	"testing"

	"agentum/internal/agentlog"
	"agentum/internal/permissions"
)

// newFixturePerms is newFixture with a permission list the endpoints edit.
func newFixturePerms(t *testing.T, list *permissions.List) *fixture {
	t.Helper()
	f := newFixture(t, nil, nil)
	f.server.perms = list
	return f
}

// TestPermissionsEndpoints checks the read and the two writes: adding a
// pattern makes the endpoint report it, removing takes it away, and both are
// journaled.
func TestPermissionsEndpoints(t *testing.T) {
	list := permissions.New()
	f := newFixturePerms(t, list)

	status, body := f.get(t, "/api/permissions")
	if status != 200 || !strings.Contains(body, `"patterns":[]`) && !strings.Contains(body, `"patterns": null`) {
		t.Fatalf("GET = %d %s", status, body)
	}

	status, body = f.post(t, "/api/permissions", map[string]string{"action": "add", "pattern": "sh scripts/check.sh"})
	if status != 200 || !strings.Contains(body, "sh scripts/check.sh") {
		t.Fatalf("POST add = %d %s", status, body)
	}
	if !list.Match("sh scripts/check.sh ./...") {
		t.Error("the added pattern does not take effect")
	}

	status, body = f.post(t, "/api/permissions", map[string]string{"action": "remove", "pattern": "sh scripts/check.sh"})
	if status != 200 {
		t.Fatalf("POST remove = %d %s", status, body)
	}
	if list.Match("sh scripts/check.sh") {
		t.Error("the removed pattern still matches")
	}

	// The refusals: an unknown action, an empty pattern, an unknown removal.
	if status, _ := f.post(t, "/api/permissions", map[string]string{"action": "wipe", "pattern": "x"}); status != 400 {
		t.Errorf("unknown action: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/permissions", map[string]string{"action": "add", "pattern": "  "}); status != 400 {
		t.Errorf("empty pattern: status = %d, want 400", status)
	}
	if status, _ := f.post(t, "/api/permissions", map[string]string{"action": "remove", "pattern": "нет"}); status != 400 {
		t.Errorf("unknown removal: status = %d, want 400", status)
	}

	// The change is on the event feed.
	found := false
	for _, ev := range f.journal.Snapshot() {
		if ev.Kind == agentlog.KindPermissionsUpdated && ev.Payload["pattern"] == "sh scripts/check.sh" {
			found = true
		}
	}
	if !found {
		t.Error("the journal misses the permissions_updated event")
	}
}

// TestPermissionsUnavailable checks that a run without a list reports the
// conflict instead of pretending.
func TestPermissionsUnavailable(t *testing.T) {
	f := newFixture(t, nil, nil)
	if status, _ := f.get(t, "/api/permissions"); status != 409 {
		t.Errorf("GET without a list: status = %d, want 409", status)
	}
	if status, _ := f.post(t, "/api/permissions", map[string]string{"action": "add", "pattern": "x"}); status != 409 {
		t.Errorf("POST without a list: status = %d, want 409", status)
	}
}
