package uiserver

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/providers/usage"
)

// fixture is an interface under test with the project it drives.
type fixture struct {
	server   *Server
	project  *orchestr.Project
	journal  *agentlog.Journal
	tracker  *usage.Tracker
	broker   *Broker
	provider *fakeProvider
	http     *httptest.Server
	token    string
}

// newFixture builds a project on a scripted provider and serves the interface
// over it. Slots are the slot specifications to use; when none are given, one
// "chat" slot on the model "demo" is used.
func newFixture(t *testing.T, slots []orchestr.SlotSpec, pool *core.ToolRegistry) *fixture {
	t.Helper()
	return newFixtureSettings(t, slots, pool, "")
}

// newFixtureSettings is newFixture with a settings file the interface may
// read and write; an empty path disables the settings endpoints.
func newFixtureSettings(t *testing.T, slots []orchestr.SlotSpec, pool *core.ToolRegistry, settingsPath string) *fixture {
	t.Helper()
	provider := &fakeProvider{}
	journal := agentlog.NewJournal(0)
	tracker := usage.NewTracker()
	tracker.SetPricing("demo", 1, 2)
	// The provider is accounted like the registry accounts a real client, so the
	// interface sees the same numbers the CLI prints under /usage.
	// The fake knows a second model, so a test can switch a slot through the
	// interface and watch the card follow.
	fake := usage.New(provider, tracker, "demo")
	resolver := fakeResolver{"demo": fake, "другая": fake}
	if len(slots) == 0 {
		slots = []orchestr.SlotSpec{{Role: "chat", Model: "demo", BudgetTokens: 10000}}
	}
	project, err := orchestr.NewProject(orchestr.Options{
		Slots: slots, Provider: resolver, Pool: pool, Journal: journal,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(project.Shutdown)
	server, err := New(Options{
		Project: project, Journal: journal, Usage: tracker,
		Endpoint: "http://127.0.0.1:9/v1", Workspace: "/tmp/demo", Run: "тест", Token: "tok",
		SettingsPath: settingsPath,
		ToolPool:     pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		server: server, project: project, journal: journal, tracker: tracker,
		provider: provider, token: server.Token(),
	}
	f.http = httptest.NewServer(server.Handler())
	t.Cleanup(f.http.Close)
	return f
}

// useConfirm lets a broker answer the commands of this fixture and points it at
// the journal, so its questions travel on the event stream. Call it before the
// first request.
func (f *fixture) useConfirm(broker *Broker) {
	broker.journal = f.journal
	f.server.confirm = broker
}

// withReplies scripts the answers of the provider.
func (f *fixture) withReplies(replies ...[]core.StreamEvent) *fixture {
	f.provider.replies = replies
	return f
}

// get performs an authenticated GET and returns the status and the body.
func (f *fixture) get(t *testing.T, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.http.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Agentum-Token", f.token)
	return f.do(t, req)
}

// post performs an authenticated POST with a JSON body.
func (f *fixture) post(t *testing.T, path string, body any) (int, string) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, f.http.URL+path, strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Agentum-Token", f.token)
	req.Header.Set("Content-Type", "application/json")
	return f.do(t, req)
}

func (f *fixture) do(t *testing.T, req *http.Request) (int, string) {
	t.Helper()
	resp, err := f.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(data)
}

// frame is one Server-Sent Event frame with its payload decoded.
type frame struct {
	event string
	data  map[string]string
}

// parseSSE splits a complete SSE body into frames.
func parseSSE(t *testing.T, body string) []frame {
	t.Helper()
	var frames []frame
	for _, block := range strings.Split(body, "\n\n") {
		current := frame{}
		for _, line := range strings.Split(block, "\n") {
			event, isEvent := strings.CutPrefix(line, "event: ")
			data, isData := strings.CutPrefix(line, "data: ")
			switch {
			case isEvent:
				current.event = event
			case isData:
				current.data = map[string]string{}
				if err := json.Unmarshal([]byte(data), &current.data); err != nil {
					t.Fatalf("decode %s frame data: %v", event, err)
				}
			}
		}
		if current.event != "" {
			frames = append(frames, current)
		}
	}
	return frames
}

// find returns the first frame with the given event name.
func find(frames []frame, event string) (frame, bool) {
	for _, f := range frames {
		if f.event == event {
			return f, true
		}
	}
	return frame{}, false
}

// journalEvents reads the frames of a live event stream until the wanted event
// kind arrives, so a test can follow the project as it works.
func (f *fixture) journalEvents(t *testing.T, want string) []agentlog.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.http.URL+"/api/events?token="+f.token, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := f.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	var out []agentlog.Event
	for len(out) < 32 {
		line, err := reader.ReadString('\n')
		if err != nil {
			break
		}
		data, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "data: ")
		if !ok {
			continue
		}
		var ev agentlog.Event
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			t.Fatalf("decode journal frame: %v", err)
		}
		out = append(out, ev)
		if ev.Kind == want {
			break
		}
	}
	return out
}
