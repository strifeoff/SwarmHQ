package uiserver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/automation"
	"agentum/internal/core"
	"agentum/internal/network"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
)

func TestDesktopLocalRuntime(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			fmt.Fprint(w, "{}")
			return
		}
		data, _ := io.ReadAll(r.Body)
		text := string(data)
		answer := "done"
		if strings.Contains(text, `"tools":[`) {
			t.Error("unexpected native tools")
		}
		step := calls.Add(1)
		if step != 2 && strings.Contains(text, "image_url") {
			t.Error("unexpected image")
		}
		switch step {
		case 1:
			if strings.Contains(text, "computer") {
				t.Error("planner received desktop tool")
			}
		case 2:
			if !strings.Contains(text, "data:image/png;base64,") {
				t.Error("no probe")
			}
			answer = "text only"
		case 3:
			answer = `{"computer":{"action":"screenshot"}}`
		case 4:
			_, tail, ok := strings.Cut(text, "frame=")
			if !ok || !strings.Contains(tail, "Test button") {
				t.Error("no controls")
				break
			}
			frame, _, _ := strings.Cut(tail, ",")
			answer = fmt.Sprintf(`{"computer":{"action":"click","element":1,"frame":%q}}`, frame)
		}
		encoded, _ := json.Marshal(answer)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", encoded)
	}))
	defer server.Close()
	settings, err := resolver.ParseSettings([]byte(fmt.Sprintf(`{"model":"Local/demo","providers":[{"name":"Local","endpoint":"%s/v1","models":["demo"]}]}`, server.URL)))
	if err != nil {
		t.Fatal(err)
	}
	registry, err := providers.NewRegistry(settings)
	if err != nil {
		t.Fatal(err)
	}
	manager := network.New(t.TempDir(), settings, registry, nil)
	defer manager.Close()
	f := newFixture(t, nil, nil)
	rt := projectRuntime{manager: manager, project: f.server.project, mcp: &teamMCP{}}
	driver := &textScreen{}
	driver.w.Handle = 1
	driver.item = uiControl{Name: "Test button", X: 52, Y: 60}
	d := &desktopTool{driver: driver, options: screenOptions{Role: "worker", Mode: "auto", JSON: true}, expires: time.Now().Add(time.Minute)}
	defer d.stop()
	rt.mcp.roles.Store("job", []core.Tool{d})
	in := automation.Call{Prompt: "test", RoleGrant: "job", Placement: automation.Placement{Class: "local", Ref: "Local/demo", Binding: rt.binding("Local/demo")}}
	if _, err := rt.Execute(t.Context(), in, func(string) {}); err != nil {
		t.Fatal(err)
	}
	in.Desktop = true
	in.Agent.Name = "other"
	if _, err := rt.Execute(t.Context(), in, func(string) {}); err == nil {
		t.Fatal("desktop grant accepted for another role")
	}
	in.Agent.Name = "worker"
	reply, err := rt.Execute(t.Context(), in, func(string) {})
	if err != nil || calls.Load() != 5 || d.mode != "uia" || reply.Text != "done" || driver.actions != 1 {
		t.Fatal(err, calls.Load(), d.mode, reply, driver.actions)
	}
}
