package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// projectServer answers /v1/chat/completions for the two project models with
// scripted buffered replies: "orch" delegates through spawn_task, collects
// the worker result, and answers; "work" writes a file and answers. Every
// reply carries usage, so the exact token counts flow through the accounting.
type projectServer struct {
	mu    sync.Mutex
	count map[string]int
}

func (s *projectServer) next(model string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.count[model]++
	return s.count[model]
}

func (s *projectServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	n := s.next(req.Model)
	var body string
	switch req.Model {
	case "orch":
		switch n {
		case 1:
			body = toolReply("s1", "spawn_task", `{"role":"worker","prompt":"сделай отчёт"}`)
		case 2:
			body = toolReply("c1", "collect_result", `{"taskID":"t2"}`)
		default:
			body = textReply("всё готово")
		}
	case "work":
		switch n {
		case 1:
			body = toolReply("w1", "write_file", `{"path":"notes.md","content":"текст отчёта"}`)
		default:
			body = textReply("отчёт готов")
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, body)
}

// toolReply is one buffered completion that asks for a tool call.
func toolReply(id, name, args string) string {
	escaped, _ := json.Marshal(args)
	return fmt.Sprintf(`{"choices":[{"message":{"content":"","tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%s}}]}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`, id, name, escaped)
}

// textReply is one buffered completion with an answer.
func textReply(text string) string {
	escaped, _ := json.Marshal(text)
	return fmt.Sprintf(`{"choices":[{"message":{"content":%s}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`, escaped)
}

// projectSpec writes a project specification for the tests.
func projectSpec(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "project.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

const twoSlotSpec = `{
  "slots": [
    {"role": "orchestrator", "model": "orch", "system": "Делегируй работу воркерам.", "budgetTokens": 1000},
    {"role": "worker", "model": "work", "tools": ["write_file"], "budgetTokens": 1000}
  ]
}`

// TestRunProjectDelegation walks the whole project mode: the orchestrator
// delegates to the worker through spawn_task, the worker writes a file, the
// orchestrator collects the compressed result, and the journal and /slots
// tell the story.
func TestRunProjectDelegation(t *testing.T) {
	server := &projectServer{count: map[string]int{}}
	srv := httptest.NewServer(server)
	t.Cleanup(srv.Close)

	workspace := t.TempDir()
	input := strings.NewReader("делег\n/slots\n/events 40\n/quit\n")
	var output strings.Builder
	err := run(settingsFile(t, srv.URL), input, &output, options{workspace: workspace, project: projectSpec(t, twoSlotSpec)})
	if err != nil {
		t.Fatal(err)
	}
	srv.Close() // wait for the handlers before inspecting the counts

	out := output.String()
	for _, want := range []string{
		"Проект |",
		"Слот «orchestrator»",
		"Слот «worker»",
		"израсходовано 54", // three orchestrator requests at 18 tokens
		"израсходовано 36", // two worker requests at 18 tokens
		"[инструмент] spawn_task",
		"Задача t2 (worker): готова",
		"всё готово",
		"task_spawned",
		"turn_start",
		"tool=write_file",
		"tool=collect_result",
		"tokens_used",
		"task_done",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in output:\n%s", want, out)
		}
	}
	if server.count["orch"] != 3 || server.count["work"] != 2 {
		t.Errorf("requests: orch %d, work %d, want 3 and 2", server.count["orch"], server.count["work"])
	}
	// The worker wrote its file into the workspace.
	data, err := os.ReadFile(filepath.Join(workspace, "notes.md"))
	if err != nil || string(data) != "текст отчёта" {
		t.Errorf("notes.md = %q, %v", data, err)
	}
}

// TestRunProjectSpawnCancel checks the background task commands: /spawn
// reports the task, /cancel reaches it, and /events shows the journal.
func TestRunProjectSpawnCancel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, textReply("готово"))
	}))
	t.Cleanup(server.Close)

	spec := projectSpec(t, `{
      "slots": [
        {"role": "orchestrator", "model": "orch", "budgetTokens": 100},
        {"role": "worker", "model": "work", "budgetTokens": 100}
      ]
    }`)
	input := strings.NewReader("/spawn worker сделай\n/slots\n/cancel t1\n/events 20\n/spawn\n/cancel t99\n/quit\n")
	var output strings.Builder
	// A temporary workspace keeps the run state (.agentum) out of the source
	// tree while the test runs.
	err := run(settingsFile(t, server.URL), input, &output, options{workspace: t.TempDir(), project: spec})
	if err != nil {
		t.Fatal(err)
	}
	out := output.String()
	for _, want := range []string{
		"Задача t1 создана в слоте worker (в фоне).",
		"Использование: /spawn РОЛЬ ЗАПРОС",
		"Не удалось отменить:",
		"task_spawned",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in output:\n%s", want, out)
		}
	}
}

// TestRunProjectBadSpec checks that a broken specification fails with a
// readable error before anything starts.
func TestRunProjectBadSpec(t *testing.T) {
	for _, spec := range []string{
		`{`,
		`{"slots":[]}`,
		`{"slots":[{"role":"worker","model":"m","budgetTokens":0}]}`,
	} {
		err := run(settingsFile(t, "http://127.0.0.1:1"), strings.NewReader("/quit\n"), &strings.Builder{}, options{project: projectSpec(t, spec)})
		if err == nil || !strings.Contains(err.Error(), "проект:") {
			t.Errorf("spec %s: error = %v, want a project error", spec, err)
		}
	}
}

// TestRunProjectRejectsABadWorkspaceSpec checks the workspace field of the slot
// specification: a broken one is refused before the project starts.
func TestRunProjectRejectsABadWorkspaceSpec(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{"unknown type", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"ftp"}}]}`, "unknown workspace type"},
		{"ssh without host", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"ssh"}}]}`, "needs host"},
		{"local with host", `{"slots":[{"role":"w","model":"m","budgetTokens":1,"workspace":{"type":"local","host":"box"}}]}`, "does not take host"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := run(settingsFile(t, "http://127.0.0.1:1"), strings.NewReader("/quit\n"), &strings.Builder{}, options{project: projectSpec(t, test.body)})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %v, want it to mention %q", err, test.want)
			}
		})
	}
}

// TestSSHPassword reads the interactive password: it is the only way a password
// reaches a workspace, and an empty line means "try the key only".
func TestSSHPassword(t *testing.T) {
	var out strings.Builder
	ask := sshPassword(bufio.NewScanner(strings.NewReader("\nсекрет\n")), &out)
	if got, err := ask(); err != nil || got != "" {
		t.Errorf("the first answer = %q, %v; want an empty password", got, err)
	}
	if got, err := ask(); err != nil || got != "секрет" {
		t.Errorf("the second answer = %q, %v; want секрет", got, err)
	}
	if !strings.Contains(out.String(), "Пароль SSH") {
		t.Errorf("the prompt was not printed: %q", out.String())
	}
	if _, err := sshPassword(bufio.NewScanner(strings.NewReader("")), &out)(); err == nil {
		t.Error("a closed input was accepted")
	}
}

// countingServer answers /v1/chat/completions and counts the requests per model,
// so a test can script a different reply for every round.
type countingServer struct {
	mu    sync.Mutex
	count map[string]int
	body  func(model string, round int) string
}

func (s *countingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.count[req.Model]++
	round := s.count[req.Model]
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, s.body(req.Model, round))
}

// slotSpec writes a specification with one slot over the given workspace.
func slotSpec(t *testing.T, workspace string) string {
	t.Helper()
	return projectSpec(t, fmt.Sprintf(`{
	      "slots": [
	        {"role": "orchestrator", "model": "orch", "budgetTokens": 100},
	        {"role": "worker", "model": "work", "tools": ["write_file"], "budgetTokens": 100,
	         "workspace": %s}
	      ]
	    }`, workspace))
}

// TestRunProjectSlotWorkspace checks that a slot naming its own local workspace
// works in that directory and not in the workspace of the run, and that the
// workspace of every slot is reported when the project starts.
func TestRunProjectSlotWorkspace(t *testing.T) {
	server := &countingServer{
		count: map[string]int{},
		body: func(model string, round int) string {
			switch {
			case model == "orch" && round == 1:
				return toolReply("s1", "spawn_task", `{"role":"worker","prompt":"запиши файл"}`)
			case model == "orch" && round == 2:
				return toolReply("c1", "collect_result", `{"taskID":"t2"}`)
			case model == "work" && round == 1:
				return toolReply("w1", "write_file", `{"path":"remote.txt","content":"в своём каталоге"}`)
			default:
				return textReply("готово")
			}
		},
	}
	srv := httptest.NewServer(server)
	t.Cleanup(srv.Close)

	own, shared := t.TempDir(), t.TempDir()
	spec := slotSpec(t, fmt.Sprintf(`{"type":"local","root":%q}`, own))
	var out strings.Builder
	err := run(settingsFile(t, srv.URL), strings.NewReader("работай\n/quit\n"), &out, options{workspace: shared, project: spec})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Слот «worker»: рабочая область local "+own) {
		t.Errorf("the workspace of the slot was not reported:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(own, "remote.txt")); err != nil {
		t.Errorf("the worker did not write into its own workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(shared, "remote.txt")); err == nil {
		t.Error("the worker wrote into the workspace of the run")
	}
}

// TestRunProjectConnectLocal checks /connect for a workspace that needs no host:
// it reports the workspace instead of connecting to anything.
func TestRunProjectConnectLocal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, textReply("готово"))
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	spec := slotSpec(t, fmt.Sprintf(`{"type":"local","root":%q}`, dir))
	var out strings.Builder
	if err := run(settingsFile(t, srv.URL), strings.NewReader("/connect\n/connect worker\n/connect нет\n/quit\n"), &out, options{workspace: t.TempDir(), project: spec}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"Рабочая область: local " + dir, "Цель: локально", "Песочница:"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in output:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "нет слота «нет»") {
		t.Errorf("an unknown role was not reported:\n%s", text)
	}
}

// TestRunProjectConnectSSH checks the diagnostics of an ssh workspace whose host
// cannot be reached: /connect fails with a readable message and asks for no
// password, because a key or the ssh agent is all it was given.
func TestRunProjectConnectSSH(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, textReply("готово"))
	}))
	t.Cleanup(srv.Close)

	spec := slotSpec(t, `{"type":"ssh","host":"127.0.0.1:1","user":"alice","keyPath":"agent","connectTimeoutSeconds":2}`)
	var out strings.Builder
	if err := run(settingsFile(t, srv.URL), strings.NewReader("/connect worker\n/quit\n"), &out, options{workspace: t.TempDir(), project: spec}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "Не удалось проверить рабочую область") {
		t.Errorf("the failed check was not reported:\n%s", text)
	}
	if !strings.Contains(text, "127.0.0.1:1") {
		t.Errorf("the address was not named:\n%s", text)
	}
	if strings.Contains(text, "Пароль SSH") {
		t.Errorf("/connect asked for a password it never needed:\n%s", text)
	}
}
