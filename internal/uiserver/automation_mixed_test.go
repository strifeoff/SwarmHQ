package uiserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/automation"
	"agentum/internal/chatgptauth"
	"agentum/internal/foundation"
	"agentum/internal/network"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
	"github.com/google/uuid"
)

// Exercise both real transport adapters without sending project data to any
// external service. Only the two loopback test servers can receive requests.
func TestMixedTeamChatGPTAndStrata(t *testing.T) {
	runMixedTeam(t, false)
}

func TestHybridTeamChatGPTAndStrata(t *testing.T) {
	runMixedTeam(t, true)
}

func runMixedTeam(t *testing.T, hybrid bool) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := chatgptauth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Set(chatgptauth.Tokens{AccessToken: "test-only", AccountID: "test", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var remote, local atomic.Int32
	var workerID, cloudID atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model                  string
			Effort                 string `json:"reasoning_effort"`
			Tools, Input, Messages json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			http.Error(w, "invalid input", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch r.URL.Path {
		case "/responses":
			if r.Header.Get("Authorization") != "Bearer test-only" {
				t.Error("wrong test authentication")
			}
			remote.Add(1)
			var output string
			switch in.Model {
			case "planner":
				if remote.Load() == 1 {
					output = fmt.Sprintf(`{"summary":"Plan","question":"","tasks":[{"id":"local","agent":"%s","prompt":"write","depends":[],"priority":1,"criteria":"code"},{"id":"cloud","agent":"%s","prompt":"document","depends":["local"],"priority":1,"criteria":"docs"}]}`, workerID.Load(), cloudID.Load())
				} else {
					output = `{"accepted":true,"report":"Ready"}`
				}
			case "coder":
				if hybrid && remote.Load() == 2 && !strings.Contains(string(in.Input), "use-main-api") {
					t.Error("board message missing from cloud request")
				}
				output = `{"result":"docs","changes":[{"path":"README.md","content":"Demo"}]}`
			default:
				t.Error("wrong model")
			}
			data, _ := json.Marshal(output)
			fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":%s}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n", data)
		case "/v1/chat/completions":
			n := local.Add(1)
			if in.Model != "qwen" || r.Header.Get("Authorization") != "" {
				t.Error("unexpected local request")
			}
			if hybrid && n == 1 {
				if in.Effort != "medium" {
					t.Error("expected automatic effort")
				}
				http.Error(w, "reasoning_effort unsupported", 400)
				return
			}
			if hybrid && n == 2 {
				if in.Effort != "" || !strings.Contains(string(in.Tools), "team_board") {
					t.Error("missing board after fallback")
				}
				fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"send1","type":"function","function":{"name":"team_board","arguments":"{\"action\":\"send\",\"to\":\"cloud\",\"text\":\"use-main-api\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
				return
			}
			if hybrid && n == 3 && (in.Effort != "" || !strings.Contains(string(in.Messages), "Записано на доску")) {
				t.Error("message not recorded")
			}
			data, _ := json.Marshal(`{"result":"code","changes":[{"path":"main.go","content":"package main"}]}`)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", data)
		default:
			t.Error("unexpected endpoint")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	settings, err := resolver.ParseSettings([]byte(fmt.Sprintf(`{"model":"Strata/qwen","providers":[{"name":"Strata","endpoint":"%s/v1","models":["qwen"]},{"name":"ChatGPT","auth":"chatgpt","endpoint":"%s","models":["planner","coder"]},{"name":"LAN","endpoint":"http://192.168.56.1:47832/v1","models":["qwen"]}]}`, server.URL, server.URL)))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.NewRegistry(settings, providers.WithChatGPTAuth(store))
	if err != nil {
		t.Fatal(err)
	}
	m := network.New(t.TempDir(), settings, reg, nil)
	defer m.Close()
	f := newFixture(t, nil, nil)
	rt := projectRuntime{manager: m, project: f.server.project}
	root := t.TempDir()
	db, err := foundation.Open(t.TempDir(), root, "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c, err := automation.Open(db, root, rt)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	models := map[string]automation.Placement{}
	for _, p := range rt.Catalog(ctx).Models {
		models[p.Ref] = p
	}
	if models["LAN/qwen"].Class != "lan" || models["ChatGPT/planner"].Class != "cloud" || models["Strata/qwen"].Class != "local" {
		t.Fatal("route classification", models)
	}
	cmd := func(r automation.Request) string {
		t.Helper()
		r.Key = uuid.NewString()
		id, err := c.Command(ctx, r)
		if err != nil {
			t.Fatal(r.Action, err)
		}
		return id
	}
	add := func(name, ref string) string {
		return cmd(automation.Request{Action: "agent", Agent: automation.Agent{Name: name, Role: name, Model: ref}})
	}
	lead := add("Прораб", "ChatGPT/planner")
	cloud := add("Кодер", "ChatGPT/coder")
	cloudID.Store(cloud)
	localAgent := add("Кодер 2", "Strata/qwen")
	workerID.Store(localAgent)
	r := automation.Request{Key: uuid.NewString(), Action: "start", Spec: automation.Spec{Goal: "Demo", Mode: "developer", Pipeline: "initial", Team: []string{lead, cloud, localAgent}, Lead: lead, Parallel: 2, Strategy: "assisted"}}
	r.Spec.Hybrid = hybrid
	if _, err = c.Command(ctx, r); !errors.Is(err, foundation.ErrDenied) || !strings.Contains(err.Error(), "Прораб") {
		t.Fatal("missing recipient in refusal", err)
	}
	w := httptest.NewRecorder()
	foundationError(w, err)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "ChatGPT/planner") {
		t.Fatal("missing API diagnostic")
	}
	r.Spec.External = true
	r.Targets = map[string]string{lead: "outdated", cloud: models["ChatGPT/coder"].Binding, localAgent: models["Strata/qwen"].Binding}
	if _, err = c.Command(ctx, r); !errors.Is(err, foundation.ErrConflict) {
		t.Fatal("stale target accepted", err)
	}
	if remote.Load() != 0 || local.Load() != 0 {
		t.Fatal("request before consent")
	}
	r.Targets[lead] = models["ChatGPT/planner"].Binding
	id := cmd(r)
	wait := func(state string) automation.Job {
		t.Helper()
		for {
			j, err := c.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			if j.State == state {
				return j
			}
			if j.State == "blocked" || ctx.Err() != nil {
				t.Fatalf("expected %s, got %s (%s, %s)", state, j.State, j.Stage, j.Reason)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	j := wait("waiting_plan")
	if remote.Load() != 1 || local.Load() != 0 {
		t.Fatal("workers started before plan approval")
	}
	cmd(automation.Request{Action: "approve", ID: id, Version: j.Version})
	j = wait("waiting_release")
	if hybrid {
		if local.Load() != 4 || remote.Load() != 4 || len(j.Messages) != 3 || j.Report != "Ready" || j.Tasks[1].Attempts[0].Reasoning != "auto" {
			t.Fatal("hybrid handoff", local.Load(), remote.Load(), j.Messages)
		}
	} else if local.Load() != 1 || remote.Load() != 3 || j.Report != "Ready" {
		t.Fatal("incomplete handoff")
	}
	cmd(automation.Request{Action: "approve", ID: id, Version: j.Version})
	wait("completed")
}
