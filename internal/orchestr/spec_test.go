package orchestr

import (
	"strings"
	"testing"
)

func TestParseSpec(t *testing.T) {
	spec, err := ParseSpec([]byte(`{"slots":[
		{"role":"orchestrator","model":"lan/main","system":"делег","budgetTokens":1000},
		{"role":"worker","model":"work","tools":["write_file","read_file"],"budgetTokens":500}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Slots) != 2 {
		t.Fatalf("slots = %d, want 2", len(spec.Slots))
	}
	first := spec.Slots[0]
	if first.Role != OrchestratorRole || first.Model != "lan/main" || first.System != "делег" || first.BudgetTokens != 1000 {
		t.Errorf("slot 0 = %+v", first)
	}
	second := spec.Slots[1]
	if second.Role != "worker" || strings.Join(second.Tools, ",") != "write_file,read_file" || second.BudgetTokens != 500 {
		t.Errorf("slot 1 = %+v", second)
	}
}

func TestParseSpecErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{"broken JSON", `{`, "decode project spec"},
		{"no slots", `{"slots":[]}`, "at least one slot"},
		{"no role", `{"slots":[{"model":"m","budgetTokens":1}]}`, "role is required"},
		{"blank role", `{"slots":[{"role":"  ","model":"m","budgetTokens":1}]}`, "role is required"},
		{"duplicate role", `{"slots":[{"role":"w","model":"m","budgetTokens":1},{"role":"w","model":"n","budgetTokens":1}]}`, "duplicate slot role"},
		{"zero budget", `{"slots":[{"role":"w","model":"m","budgetTokens":0}]}`, "budgetTokens must be positive"},
		{"negative budget", `{"slots":[{"role":"w","model":"m","budgetTokens":-5}]}`, "budgetTokens must be positive"},
		{"no model", `{"slots":[{"role":"w","budgetTokens":1}]}`, "model is required"},
		{"empty tool name", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"tools":[""]}]}`, "empty tool name"},
		{"unknown workspace type", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"ftp"}}]}`, "unknown workspace type"},
		{"ssh without host", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"ssh"}}]}`, `needs host`},
		{"ssh host with a space", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"ssh","host":"a b"}}]}`, "not one address"},
		{"ssh negative timeout", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"ssh","host":"h","connectTimeoutSeconds":-1}}]}`, "must not be negative"},
		{"local with host", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"local","host":"h"}}]}`, `does not take host`},
		{"local with user", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"local","user":"u"}}]}`, `does not take user`},
		{"local with keyPath", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"local","keyPath":"k"}}]}`, `does not take keyPath`},
		{"local with timeout", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"local","connectTimeoutSeconds":5}}]}`, `does not take connectTimeoutSeconds`},
		{"data policy empty name", `{"slots":[{"role":"w","model":"m","budgetTokens":1}],"data_policy":{"allow":["  "]}}`, "empty provider name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseSpec([]byte(test.body))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("ParseSpec error = %v, want it to contain %q", err, test.want)
			}
		})
	}
}

// TestParseSpecDataPolicy checks the data_policy section of the specification:
// both spellings of the allow list parse, and an absent section stays nil so
// the strictest default applies.
func TestParseSpecDataPolicy(t *testing.T) {
	spec, err := ParseSpec([]byte(`{"slots":[{"role":"w","model":"m","budgetTokens":1}],"data_policy":{"allow":["lan"],"allow_providers":["home-pc"],"deny_cloud":true,"allow_internet_tools":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	pol := spec.DataPolicy
	if pol == nil || strings.Join(pol.Allow, ",") != "lan" || strings.Join(pol.AllowProviders, ",") != "home-pc" {
		t.Fatalf("data policy = %+v", pol)
	}
	if !pol.DenyCloud || pol.AllowInternetTools {
		t.Errorf("data policy flags = %+v", pol)
	}
	plain, err := ParseSpec([]byte(`{"slots":[{"role":"w","model":"m","budgetTokens":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if plain.DataPolicy != nil {
		t.Errorf("an absent data_policy section parsed as %+v", plain.DataPolicy)
	}
}

func TestParseSpecWorkspace(t *testing.T) {
	spec, err := ParseSpec([]byte(`{"slots":[
		{"role":"plain","model":"m","budgetTokens":1},
		{"role":"local","model":"m","budgetTokens":1,"workspace":{"type":"local","root":"/srv/demo"}},
		{"role":"remote","model":"m","budgetTokens":1,"workspace":{"type":"ssh","host":"box:2222","user":"alice","keyPath":"agent","root":"/srv/remote","connectTimeoutSeconds":7}}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	plain := spec.Slots[0].Workspace
	if plain.Kind() != WorkspaceLocal || !plain.UsesRunWorkspace() || plain.IsSSH() {
		t.Errorf("a slot without the field = %+v, want the local workspace of the run", plain)
	}
	local := spec.Slots[1].Workspace
	if local.Kind() != WorkspaceLocal || local.UsesRunWorkspace() || local.Root != "/srv/demo" {
		t.Errorf("the local slot = %+v", local)
	}
	remote := spec.Slots[2].Workspace
	if !remote.IsSSH() || remote.UsesRunWorkspace() {
		t.Errorf("the remote slot = %+v", remote)
	}
	if remote.Host != "box:2222" || remote.User != "alice" || remote.KeyPath != "agent" || remote.Root != "/srv/remote" || remote.ConnectTimeoutSeconds != 7 {
		t.Errorf("the remote slot lost its settings: %+v", remote)
	}
	if got, want := remote.String(), "ssh alice@box:2222"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	if got, want := local.String(), "local /srv/demo"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	if got, want := plain.String(), "local"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	// The user taken from "user@host" is reported the same way.
	host := WorkspaceSpec{Type: WorkspaceSSH, Host: "alice@box"}
	if got, want := host.String(), "ssh alice@box"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestParseSpecKeepsTheJSONShape(t *testing.T) {
	// The specification is read from JSON, so the field names are part of the
	// contract.
	spec, err := ParseSpec([]byte(`{"slots":[{"role":"w","model":"m","budgetTokens":1,
		"workspace":{"type":"ssh","host":"box","user":"alice","keyPath":"/k","root":"/srv"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := spec.Slots[0].Workspace
	if got.Type != WorkspaceSSH || got.Host != "box" || got.User != "alice" || got.KeyPath != "/k" || got.Root != "/srv" {
		t.Errorf("the workspace field was not read: %+v", got)
	}
}
