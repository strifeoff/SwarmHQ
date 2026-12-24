package automation

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentum/internal/core"
)

func TestSpeedWindowAndLoopDetection(t *testing.T) {
	start := time.Now()
	var m rateMeter
	for i := 0; i <= 30; i++ {
		m.add(start.Add(time.Duration(i)*time.Second), 1+i*14)
	}
	if v := m.rate(start.Add(30 * time.Second)); v != 14 {
		t.Fatalf("rate %v", v)
	}
	if v := m.rate(start.Add(42 * time.Second)); v != 0 {
		t.Fatalf("idle rate %v", v)
	}
	if !core.RepeatedTail(strings.Repeat("This distinct repeated line has enough characters for a meaningful match. ", 5)) || core.RepeatedTail(strings.Repeat(" ", 2048)) || core.RepeatedTail("a short sentence") {
		t.Fatal("loop detector")
	}
}
func TestSupervisorActOnlyOnLiveRisk(t *testing.T) {
	for _, phase := range []string{"writing", "thinking"} {
		t.Run(phase, func(t *testing.T) { checkSupervisorRisk(t, phase) })
	}
}

func checkSupervisorRisk(t *testing.T, phase string) {
	limits := core.DefaultRoleLimits()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := setup(t, simulation{func(ctx context.Context, in Call) (string, error) {
		if len(in.MCP) > 0 || strings.Contains(in.Prompt, "private") || !strings.Contains(in.Prompt, "loop") {
			t.Error("wrong supervision input")
			return "", invalid
		}
		return `{"actions":[{"task":"one","strategy":"by_file"},{"task":"two","strategy":"compact"}]}`, nil
	}})
	now := time.Now().UTC()
	j := Job{ID: "test", Team: map[string]Agent{"lead": {ID: "lead", Name: "lead", Model: "local/demo", Limits: &limits}, "worker": {ID: "worker", Name: "worker", Model: "local/demo", Limits: &limits}}, Bindings: map[string]string{"lead": "pin"}, Spec: Spec{Mode: Developer, Lead: "lead", ChatRoles: []string{"lead", "worker"}, Parallel: 2}, State: "running"}
	for _, id := range []string{"one", "two"} {
		j.Tasks = append(j.Tasks, Task{Kind: "work", State: "running", Assignment: Assignment{ID: id, Agent: "worker"}, Attempts: []Attempt{{ID: id, Agent: "worker", Start: now.Add(-6 * time.Minute)}}})
	}
	f.mu.Lock()
	f.jobs[j.ID] = j
	stopOne := false
	// Use the real activity leases with a second worker on a different node.
	first := &lease{attempt: "one", Live: Live{Job: j.ID, Task: "one", Phase: "writing", LastActivity: now, Text: strings.Repeat("private output repeated as a long sentence with many distinct symbols. ", 5)}, cancel: func() { stopOne = true; cancel() }}
	if phase == "thinking" {
		core.StreamReasoning(core.WithLocalReasoning(core.WithThinkingBuffer(ctx, &first.thinking)), first.Text)
		first.Text = ""
		first.Phase = phase
	}
	second := &lease{attempt: "two", Live: Live{Job: j.ID, Task: "two", Phase: "writing", Text: "private healthy output", LastActivity: now}, cancel: func() { t.Error("healthy task cancelled") }}
	f.active["test/one"] = first
	f.active["test/two"] = second
	f.supervise(f.rt.Catalog(ctx), now)
	f.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("monitor didn't act")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !stopOne || first.intervention != "by_file" || second.intervention != "" || len(f.jobs[j.ID].Checks) != 1 {
		t.Fatal("invalid strategy decision", f.fault)
	}
}
