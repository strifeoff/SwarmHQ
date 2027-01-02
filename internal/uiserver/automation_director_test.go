package uiserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"agentum/internal/automation"
	"agentum/internal/core"
	"agentum/internal/network"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
)

func TestDirectorTerminalTool(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, "{}")
			return
		}
		count.Add(1)
		var input struct{ Tools []core.ToolSpec }
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Tools) != 1 || input.Tools[0].Function.Name != "create_plan" {
			t.Error("wrong routing tools")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"one\",\"type\":\"function\",\"function\":{\"name\":\"create_plan\",\"arguments\":\"{\\\"scope\\\":\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"new\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	settings, err := resolver.ParseSettings([]byte(fmt.Sprintf("{\"model\":\"Local/demo\",\"providers\":[{\"name\":\"Local\",\"endpoint\":\"%s/v1\",\"models\":[\"demo\"]}]}", server.URL)))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.NewRegistry(settings)
	if err != nil {
		t.Fatal(err)
	}
	m := network.New(t.TempDir(), settings, reg, nil)
	defer m.Close()
	f := newFixture(t, nil, nil)
	rt := projectRuntime{manager: m, project: f.server.project}
	in := automation.Call{System: "route", Prompt: "request", Placement: automation.Placement{Ref: "Local/demo", Binding: rt.binding("Local/demo"), Tools: true}, DirectTools: []core.ToolSpec{{Type: "function", Function: core.FunctionSpec{Name: "create_plan", Parameters: map[string]any{"type": "object"}}}}}
	reply, err := rt.Execute(t.Context(), in, func(string) {})
	if err != nil || !strings.Contains(reply.Text, "create_plan") || !strings.Contains(reply.Text, "new") || count.Load() != 1 || reply.Rounds != 1 {
		t.Fatal(err, reply, count.Load())
	}
}
