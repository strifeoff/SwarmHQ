package uiserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"agentum/internal/automation"
	"agentum/internal/core"
	"agentum/internal/network"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
)

func TestLongToolSessionAndLargeAnswer(t *testing.T) {
	var turns atomic.Int32
	answer := strings.Repeat("м", 80<<10)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			fmt.Fprint(w, "{}")
			return
		}
		n := turns.Add(1)
		var request struct{ Tools []core.ToolSpec }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if n > 1 && len(request.Tools) != 2 {
			t.Error("missing on demand output reader")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n <= 8 {
			args, _ := json.Marshal(fmt.Sprintf("{\"path\":\"%d.txt\"}", n))
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"step%d\",\"type\":\"function\",\"function\":{\"name\":\"read_snapshot\",\"arguments\":%s}}]},\"finish_reason\":\"tool_calls\"}]}\n\n", n, args)
		} else {
			for i := 0; i < len(answer); i += 8192 {
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", answer[i:i+8192])
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer host.Close()
	settings, err := resolver.ParseSettings([]byte(fmt.Sprintf(`{"model":"Local/demo","providers":[{"name":"Local","endpoint":"%s/v1","models":["demo"]}]}`, host.URL)))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.NewRegistry(settings)
	if err != nil {
		t.Fatal(err)
	}
	m := network.New(t.TempDir(), settings, reg, nil)
	defer m.Close()
	rt := projectRuntime{manager: m, project: newFixture(t, nil, nil).server.project}
	files := map[string]string{}
	for n := 1; n <= 8; n++ {
		files[fmt.Sprintf("%d.txt", n)] = strings.Repeat(fmt.Sprint(n), 18000)
	}
	in := automation.Call{Prompt: "read", ReadTool: true, Files: files, Placement: automation.Placement{Class: "local", Ref: "Local/demo", Binding: rt.binding("Local/demo"), Tools: true}}
	reply, err := rt.Execute(t.Context(), in, func(string) {})
	if err != nil || reply.Rounds != 9 || reply.Text != answer || len(reply.Events) != 8 {
		t.Fatal(err, reply.Rounds, len(reply.Text), len(reply.Events))
	}
}
func TestCacheIsPrivateAndPaged(t *testing.T) {
	c := &outputCache{registry: core.NewToolRegistry()}
	raw := strings.Repeat("€", 12000)
	tool := cachedTool{snapshotTool{"file": raw}, c}
	for range 2 {
		out, err := tool.Run(context.Background(), []byte(`{"path":"file"}`))
		if err != nil || len(out) > 8192 || !strings.Contains(out, "id=1") || !utf8.ValidString(out) {
			t.Fatal(err, len(out))
		}
	}
	if len(c.data) != 1 {
		t.Fatal("unstable reference")
	}
	page := []byte(`{"id":1,"offset":4096}`)
	if s, err := c.Run(t.Context(), page); err != nil || !utf8.ValidString(s) || !strings.Contains(s, "[4095:") {
		t.Fatal(err)
	}
	if _, err := new(outputCache).Run(t.Context(), page); err == nil {
		t.Fatal("cross session access")
	}
}
