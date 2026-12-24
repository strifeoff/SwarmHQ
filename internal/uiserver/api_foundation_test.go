package uiserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentum/internal/foundation"
	"agentum/internal/network"
	"agentum/internal/providers"
	"agentum/internal/providers/resolver"
)

func TestLocalKnowledgeLifecycle(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Model    string
			Messages []struct{ Content string }
			Tools    []any
		}
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "demo" || len(req.Messages) != 2 || len(req.Tools) > 0 || !strings.Contains(req.Messages[1].Content, "Go 1.25") || strings.Contains(req.Messages[1].Content, "private") {
			t.Error("wrong request")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(foundation.Proposal{Section: "dependencies", Fact: "Uses Go", Evidence: "Go 1.25"})
		quoted, _ := json.Marshal(string(b))
		fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%s},"finish_reason":"stop"}]}

data: [DONE]

`, quoted)
	}))
	defer provider.Close()
	settings, err := resolver.ParseSettings([]byte(fmt.Sprintf(`{"providers":[{"name":"Strata","endpoint":"%s/v1","models":["demo"]}]}`, provider.URL)))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := providers.NewRegistry(settings)
	if err != nil {
		t.Fatal(err)
	}
	manager := network.New(t.TempDir(), settings, reg, nil)
	defer manager.Close()
	dir, root := t.TempDir(), t.TempDir()
	if err = os.WriteFile(filepath.Join(root, "README.md"), []byte("private\nGo 1.25"), 0600); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, nil, nil)
	open := func() *LocalFoundation {
		return &LocalFoundation{open: func() (*foundation.Engine, error) {
			return foundation.Open(dir, root, "dev", localGenerator{manager, nil})
		}}
	}
	lf := open()
	f.server.foundation = lf
	handler := f.server.Handler()
	request := func(method, path, token, project, key, rev, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "http://127.0.0.1/api/v1/"+path, strings.NewReader(body))
		r.Header.Set("X-Agentum-Token", token)
		r.Header.Set("X-Agentum-Project", project)
		r.Header.Set("Idempotency-Key", key)
		r.Header.Set("If-Match", rev)
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d expected %d: %s", path, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	get := func(path string) string { return request("GET", path, f.token, "", "", "", "", 200) }
	request("GET", "runs", "", "", "", "", "", 401)
	var v foundation.Overview
	if err = json.Unmarshal([]byte(get("runs")), &v); err != nil || len(v.Models) != 1 {
		t.Fatal(v, err)
	}
	input := `{"source":"README.md","quote":"Go 1.25","model":"Strata/demo"}`
	request("POST", "runs", f.token, "other", "create-01", "", input, 409)
	request("POST", "runs", f.token, v.Project, "create-01", "", strings.Replace(input, "Strata/demo", "Network/pc1/demo", 1), 403)
	request("POST", "runs", f.token, v.Project, "create-01", "", input+"{}", 422)
	var r foundation.Run
	if err = json.Unmarshal([]byte(request("POST", "runs", f.token, v.Project, "create-01", "", input, 202)), &r); err != nil {
		t.Fatal(err)
	}
	id := r.ID
	for end := time.Now().Add(4 * time.Second); r.State == foundation.Running; {
		if time.Now().After(end) {
			t.Fatal("timeout")
		}
		time.Sleep(10 * time.Millisecond)
		if err = json.Unmarshal([]byte(get("runs/"+id)), &r); err != nil {
			t.Fatal(err)
		}
	}
	if r.State != foundation.Waiting || calls.Load() != 1 || r.Output.Fact != "Uses Go" {
		t.Fatal(r, calls.Load())
	}
	if err = lf.Close(); err != nil {
		t.Fatal(err)
	}
	lf = open()
	defer lf.Close()
	f.server.foundation = lf
	handler = f.server.Handler()
	path := "runs/" + id + "/decision"
	body := fmt.Sprintf(`{"decision":"approve","input_digest":%q}`, r.Digest)
	request("POST", path, f.token, v.Project, "decision1", "1", body, 409)
	for range 2 {
		request("POST", path, f.token, v.Project, "decision1", "2", body, 200)
	}
	if calls.Load() != 1 || strings.Count(get("board"), "Uses Go") != 1 || strings.Count(get("events?after=1"), "knowledge.applied") != 1 {
		t.Fatal("duplicate or lost approval")
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+"/api/v1/events/stream?project="+v.Project+"&after=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Agentum-Token", f.token)
	req.Header.Set("Last-Event-ID", "3")
	client := srv.Client()
	client.Timeout = 5 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	for _, want := range []string{"id: 4", "event: change", "knowledge.applied"} {
		line, err := reader.ReadString('\n')
		if err != nil || !strings.Contains(line, want) {
			t.Fatalf("expected %q, got %q: %v", want, line, err)
		}
	}
	request("POST", "runs", f.token, v.Project, "create-02", "", input, 202)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "id: 5\n" {
		t.Fatalf("missing live event: %q, %v", line, err)
	}
}
