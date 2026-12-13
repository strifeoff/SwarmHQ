package orchestr

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"agentum/internal/core"
	"agentum/internal/policy"
)

// TestSelfDevSpec checks the self-development specification shipped at the
// repository root: it parses and carries the self-development guard flag,
// the developer slot carries the file and command
// tools over a local workspace, its system prompt carries the working rules,
// and its data policy resolves against a local provider and refuses a cloud
// one under the same name.
func TestSelfDevSpec(t *testing.T) {
	data, err := os.ReadFile("../../selfdev.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := ParseSpec(data)
	if err != nil {
		t.Fatal(err)
	}
	if !spec.SelfDev {
		t.Error("the specification does not carry the self_dev guard flag")
	}
	if len(spec.Slots) != 2 {
		t.Fatalf("slots = %d, want 2", len(spec.Slots))
	}
	orch, dev := spec.Slots[0], spec.Slots[1]
	if orch.Role != OrchestratorRole {
		t.Errorf("first slot role = %q, want the orchestrator", orch.Role)
	}
	if dev.Role != "developer" {
		t.Errorf("second slot role = %q, want developer", dev.Role)
	}
	// The developer slot carries the full workshop: precise file edits,
	// the search and git tools, and the background commands.
	want := []string{"read_file", "write_file", "edit_file", "list_dir", "search", "find_file", "run_command", "git", "run_background", "command_output", "command_stop"}
	if !reflect.DeepEqual(dev.Tools, want) {
		t.Errorf("developer tools = %v, want %v", dev.Tools, want)
	}
	if dev.Workspace.Kind() != WorkspaceLocal {
		t.Errorf("developer workspace type = %q, want local", dev.Workspace.Kind())
	}
	// The root resolves relative to the directory the run starts in, so the
	// specification ships it as "." and says so in the README.
	if strings.TrimSpace(dev.Workspace.Root) == "" {
		t.Error("the developer workspace names no root")
	}
	// The system prompts carry the working rules of the self-development.
	for _, slot := range spec.Slots {
		for _, rule := range []string{"README.md", "scripts/go.sh", ".toolchain", "build.sh"} {
			if !strings.Contains(slot.System, rule) {
				t.Errorf("slot %q system prompt misses %q", slot.Role, rule)
			}
		}
	}
	// The data policy: "lan" is allowed and the cloud is denied.
	if spec.DataPolicy == nil {
		t.Fatal("the specification carries no data policy")
	}
	local := []policy.ProviderInfo{{Name: "lan", Endpoint: "http://127.0.0.1:11434/v1", Local: true}}
	eff, err := spec.DataPolicy.Resolve(local)
	if err != nil {
		t.Fatal(err)
	}
	if !eff.AllowsProvider(local[0]) || eff.AllowsInternetTool() {
		t.Error("the resolved policy does not match the specification")
	}
	// The same provider on a public address is refused: deny_cloud holds.
	cloud := []policy.ProviderInfo{{Name: "lan", Endpoint: "https://api.example.com/v1"}}
	if _, err := spec.DataPolicy.Resolve(cloud); err == nil {
		t.Error("a cloud provider named lan was accepted under deny_cloud")
	}
}

// TestSlotHistoryRestore checks that a saved history can be handed to a slot
// before its first task, and that the next request of the slot continues from
// the restored place.
func TestSlotHistoryRestore(t *testing.T) {
	provider := &fakeProvider{replies: [][]core.StreamEvent{
		{{Kind: core.EventText, Text: "продолжаю"}},
	}}
	project, err := NewProject(Options{
		Slots:    []SlotSpec{{Role: "worker", Model: "m", BudgetTokens: 100}},
		Provider: fakeResolver{"m": provider},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Shutdown()
	slot, ok := project.Slot("worker")
	if !ok {
		t.Fatal("the slot is missing")
	}
	if got := slot.History(); len(got) != 0 {
		t.Errorf("a fresh slot history = %+v, want empty", got)
	}
	restored := []core.Message{
		{Role: "user", Content: "раньше"},
		{Role: "assistant", Content: "отвечал"},
	}
	slot.RestoreHistory(restored)
	if got := slot.History(); !reflect.DeepEqual(got, restored) {
		t.Errorf("History() = %+v, want %+v", got, restored)
	}
	task, err := project.Spawn("worker", "дальше", "cli")
	if err != nil {
		t.Fatal(err)
	}
	<-task.Done()
	if task.Err() != nil {
		t.Fatal(task.Err())
	}
	requests := provider.requests()
	if len(requests) != 1 || len(requests[0]) != 3 {
		t.Fatalf("requests = %+v, want the request to carry the restored history", requests)
	}
	if requests[0][0].Content != "раньше" || requests[0][2].Content != "дальше" {
		t.Errorf("restored request = %+v", requests[0])
	}
}
