package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentum/internal/appwindow"
	"agentum/internal/core"
	"agentum/internal/orchestr"
	"agentum/internal/providers/resolver"
	"agentum/internal/roles"
	"agentum/internal/tools/builtin"
)

// TestBrowserCommand checks the opener of every platform.
func TestBrowserCommand(t *testing.T) {
	for _, test := range []struct {
		goos, name string
		args       int
	}{
		{"darwin", "open", 1},
		{"windows", "rundll32", 2},
		{"linux", "xdg-open", 1},
		{"freebsd", "xdg-open", 1},
	} {
		name, args := browserCommand(test.goos, "http://127.0.0.1:1234/#token=ab")
		if name != test.name || len(args) != test.args {
			t.Errorf("browserCommand(%q) = %q, %v", test.goos, name, args)
		}
		if args[len(args)-1] != "http://127.0.0.1:1234/#token=ab" {
			t.Errorf("browserCommand(%q) lost the URL: %v", test.goos, args)
		}
	}
}

// TestInterfaceURL checks that the printed link carries the token in the
// fragment and always names the loopback address.
func TestInterfaceURL(t *testing.T) {
	tests := []struct {
		addr net.Addr
		want string
	}{
		{&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 4321}, "http://127.0.0.1:4321/#token=abc"},
		{&net.TCPAddr{IP: net.ParseIP("::1"), Port: 80}, "http://[::1]:80/#token=abc"},
		{&net.TCPAddr{IP: net.ParseIP("0.0.0.0"), Port: 8080}, "http://127.0.0.1:8080/#token=abc"},
	}
	for _, test := range tests {
		if got := interfaceURL(test.addr, "abc"); got != test.want {
			t.Errorf("interfaceURL(%v) = %q, want %q", test.addr, got, test.want)
		}
	}
}

// TestCheckAddr keeps the server on the loopback interface.
func TestCheckAddr(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "127.0.0.1:8080", "localhost:0", "[::1]:0"} {
		if err := checkAddr(addr); err != nil {
			t.Errorf("checkAddr(%q) = %v", addr, err)
		}
	}
	for _, addr := range []string{"", "0.0.0.0:8080", ":8080", "192.168.1.10:8080", "evil.example:80", "не адрес"} {
		if err := checkAddr(addr); err == nil {
			t.Errorf("checkAddr(%q) accepted a foreign address", addr)
		}
	}
}

// TestProjectSlots covers both ways the interface gets its slots: a project
// specification, or one slot for the single chat that offers every tool of the
// pool.
func TestProjectSlots(t *testing.T) {
	dir := t.TempDir()

	// The specification mode keeps its own slots.
	path := filepath.Join(dir, "project.json")
	body := `{"slots":[{"role":"orchestrator","model":"lan/main","budgetTokens":100},{"role":"worker","model":"lan/work","budgetTokens":100}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	slots, err := projectSlots(path, "", nil, "ignored", core.NewToolRegistry())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{orchestr.OrchestratorRole, "worker"}
	if len(slots) != 2 || slots[0].Role != want[0] || slots[1].Role != want[1] {
		t.Errorf("projectSlots(spec) = %+v", slots)
	}
	if _, err := projectSlots(filepath.Join(dir, "нет.json"), "", nil, "", core.NewToolRegistry()); err == nil {
		t.Error("projectSlots accepted a missing specification")
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{"slots":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := projectSlots(broken, "", nil, "", core.NewToolRegistry()); err == nil {
		t.Error("projectSlots accepted an empty specification")
	}
}

// TestRoleSlots checks the chat mode: a missing role file starts empty, a role
// without a model is served by the default one and the substitution is written
// back, the tools are filtered to the pool, and the main role learns the other
// roles.
func TestRoleSlots(t *testing.T) {
	dir := t.TempDir()
	rolesPath := filepath.Join(dir, "roles.json")
	settings, err := resolver.ParseSettings([]byte(`{"model":"lan/demo","providers":[{"name":"lan","endpoint":"http://127.0.0.1:1/v1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	pool := core.NewToolRegistry()
	if err := pool.Register(builtin.NewEcho()); err != nil {
		t.Fatal(err)
	}

	// A fresh chat starts with no roles at all: the user adds them from the
	// interface, so the missing file is never written and nothing is seeded.
	empty, err := projectSlots("", rolesPath, settings, "", pool)
	if err != nil {
		t.Fatalf("a fresh chat was refused: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("slots = %d, want no seeded roles", len(empty))
	}
	if _, err := os.Stat(rolesPath); !os.IsNotExist(err) {
		t.Errorf("the empty start wrote the role file: %v", err)
	}

	// With roles, the presets' shapes work: the substitution, the filtered
	// tools, and the role list in the main prompt.
	body := `{"version":1,"roles":[
		{"name":"оркестратор","main":true},
		{"name":"кодер","model":"lan/demo","tools":["read_file","search","echo"]}
	]}`
	if err := os.WriteFile(rolesPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	slots, err := projectSlots("", rolesPath, settings, "", pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 2 {
		t.Fatalf("slots = %d, want 2", len(slots))
	}
	var main *orchestr.SlotSpec
	for i := range slots {
		if slots[i].Model != "lan/demo" {
			t.Errorf("slot %q model = %q, want the default", slots[i].Role, slots[i].Model)
		}
		if slots[i].Main {
			spec := slots[i]
			main = &spec
		}
	}
	if main == nil {
		t.Fatal("no main slot among the roles")
	}
	// The main role sees the other roles in its prompt.
	if !strings.Contains(main.System, "кодер") {
		t.Errorf("the main prompt misses the role %q", "кодер")
	}
	// The coder asks for a tool the pool does not offer; it is filtered.
	for _, slot := range slots {
		for _, tool := range slot.Tools {
			if tool != "echo" {
				t.Errorf("slot %q kept the unavailable tool %q", slot.Role, tool)
			}
		}
	}
	// The substitution was written back to the file.
	doc, err := roles.Load(rolesPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range doc.Roles {
		if role.Model != "lan/demo" {
			t.Errorf("the file kept the empty model of %q", role.Name)
		}
	}

	// The -model flag overrides the settings.
	other := filepath.Join(dir, "other.json")
	if err := os.WriteFile(other, []byte(`{"version":1,"roles":[{"name":"а","main":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	slots, err = projectSlots("", other, settings, "other/model", pool)
	if err != nil {
		t.Fatal(err)
	}
	if slots[0].Model != "other/model" {
		t.Errorf("the -model flag was ignored: %q", slots[0].Model)
	}
	// Without any model source a role with an empty model is refused, while
	// a fresh chat — no file and no model source — stays empty and starts.
	bare := filepath.Join(dir, "bare.json")
	if err := os.WriteFile(bare, []byte(`{"version":1,"roles":[{"name":"а","main":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := projectSlots("", bare, nil, "", pool); err == nil {
		t.Error("a role without a model source was accepted")
	}
	missing := filepath.Join(dir, "missing.json")
	if _, err := projectSlots("", missing, nil, "", pool); err != nil {
		t.Errorf("the empty chat was refused: %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("the model-less start wrote the role file: %v", err)
	}
}

// TestToolPool checks the tools the slots draw from: the two internet tools
// every run carries, the demo echo under -demo-tools, and the workspace tools,
// including that run_command stays unable to run anything without a confirmer.
func TestToolPool(t *testing.T) {
	empty, root, err := toolPool(false, "", nil, nil, nil)
	if err != nil || empty.Len() != 2 || root != "" {
		t.Fatalf("toolPool(false) = %v, %q, %v", empty, root, err)
	}
	for _, name := range []string{"web_search", "web_fetch"} {
		if _, ok := empty.Get(name); !ok {
			t.Errorf("the pool misses %s", name)
		}
	}
	demo, _, err := toolPool(true, "", nil, nil, nil)
	if err != nil || demo.Len() != 3 {
		t.Fatalf("toolPool(true) = %v, %v", demo, err)
	}

	dir := t.TempDir()
	// The temporary directory may be reached through a symlink, so the root is
	// compared as the workspace resolves it.
	wantRoot, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	pool, got, poolErr := toolPool(true, dir, nil, nil, nil)
	if poolErr != nil {
		t.Fatal(poolErr)
	}
	// echo + the two internet tools + the eleven workspace tools.
	if got != wantRoot || pool.Len() != 14 {
		t.Fatalf("toolPool(workspace) = %d tools, root %q", pool.Len(), got)
	}
	tool, ok := pool.Get("run_command")
	if !ok {
		t.Fatal("the pool has no run_command")
	}
	if _, err := tool.Run(context.Background(), json.RawMessage(`{"command":"echo hi"}`)); err == nil {
		t.Error("run_command ran without a confirmer")
	}
	if _, _, err := toolPool(false, filepath.Join(dir, "нет"), nil, nil, nil); err == nil {
		t.Error("toolPool accepted a missing workspace directory")
	}
}

// TestAutoApprove checks what -yes means: everything is confirmed, nothing is
// ever waited for.
func TestAutoApprove(t *testing.T) {
	approve := autoApprove{}
	approved, err := approve.Ask("rm -rf /")
	if !approved || err != nil {
		t.Errorf("Ask() = %v, %v", approved, err)
	}
	if approve.Resolve("c1", true) {
		t.Error("Resolve reported an answer for a question that was never asked")
	}
}

// TestRunName checks the run label of the interface header.
func TestRunName(t *testing.T) {
	if got := runName(options{}); got != "диалог ролей" {
		t.Errorf("runName() = %q", got)
	}
	if got := runName(options{project: "p.json"}); got != "проект p.json" {
		t.Errorf("runName(project) = %q", got)
	}
}

// TestGuardProject walks the guard of the self-development specification in
// the interface: -yes is refused, a workspace without .git is refused,
// -no-git-check bypasses the check, and a plain specification passes freely.
func TestGuardProject(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	selfDev := write("selfdev.json", `{"self_dev": true, "slots": [{"role": "worker", "model": "lan/work", "budgetTokens": 100}]}`)
	plain := write("plain.json", `{"slots": [{"role": "worker", "model": "lan/work", "budgetTokens": 100}]}`)
	var out strings.Builder

	// -yes is refused with the explanation.
	err := guardProject(options{project: selfDev, autoApprove: true}, dir, &out)
	if err == nil || !strings.Contains(err.Error(), "-yes") {
		t.Errorf("guardProject(-yes) = %v, want the -yes refusal", err)
	}

	// A workspace without .git is refused, with the git init hint.
	err = guardProject(options{project: selfDev}, filepath.Join(dir, "нет"), &out)
	if err == nil || !strings.Contains(err.Error(), "git init") {
		t.Errorf("guardProject(no .git) = %v, want the git init hint", err)
	}

	// A git repository passes and prints the notice.
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := guardProject(options{project: selfDev}, repo, &out); err != nil {
		t.Errorf("guardProject(git repo) = %v", err)
	}
	if !strings.Contains(out.String(), "Контур саморазработки") {
		t.Errorf("the guard notice is missing:\n%s", out.String())
	}

	// A plain specification passes without any check.
	if err := guardProject(options{project: plain}, filepath.Join(dir, "нет"), &out); err != nil {
		t.Errorf("guardProject(plain) = %v", err)
	}
}

// TestContourArgs checks the command line rewriting of a contour restart:
// the -contour flag is replaced in both forms, a dangling one gets the new
// value, and the flag is appended when the run had none.
func TestContourArgs(t *testing.T) {
	for _, test := range []struct {
		name    string
		args    []string
		contour string
		want    []string
	}{
		{
			name:    "replace spaced",
			args:    []string{"-config", "settings.json", "-contour", "dev", "-project", "selfdev.json"},
			contour: "stable",
			want:    []string{"-config", "settings.json", "-contour", "stable", "-project", "selfdev.json"},
		},
		{
			name:    "replace equal",
			args:    []string{"-contour=dev", "-no-open"},
			contour: "stable",
			want:    []string{"-contour=stable", "-no-open"},
		},
		{
			name:    "append when missing",
			args:    []string{"-config", "settings.json"},
			contour: "dev",
			want:    []string{"-config", "settings.json", "-contour", "dev"},
		},
		{
			name:    "dangling flag gets the value",
			args:    []string{"-config", "s.json", "-contour"},
			contour: "dev",
			want:    []string{"-config", "s.json", "-contour", "dev"},
		},
		{
			name:    "empty command line",
			args:    nil,
			contour: "dev",
			want:    []string{"-contour", "dev"},
		},
	} {
		got := contourArgs(test.args, test.contour)
		if strings.Join(got, "\x00") != strings.Join(test.want, "\x00") {
			t.Errorf("%s: contourArgs(%q, %q) = %q, want %q", test.name, test.args, test.contour, got, test.want)
		}
	}
}

// TestDialogsAnchor checks that the dialog list is anchored to the settings
// file, so the chats stay visible when the project folder moves the workspace,
// and to the workspace fallback for a run without a settings file.
func TestDialogsAnchor(t *testing.T) {
	dir := t.TempDir()
	// An absolute settings path anchors to its own directory.
	if got := dialogsAnchor(filepath.Join(dir, "settings.json"), "/fallback"); got != dir {
		t.Errorf("absolute config: got %q, want %q", got, dir)
	}
	// A relative settings path anchors to the working directory, the way the
	// double-click start runs with a relative -config.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := dialogsAnchor("settings.json", "/fallback"); got != cwd {
		t.Errorf("relative config: got %q, want the working directory %q", got, cwd)
	}
	// A run without a settings file keeps the workspace fallback.
	if got := dialogsAnchor("", "/fallback"); got != "/fallback" {
		t.Errorf("empty config: got %q, want the fallback", got)
	}
	if got := dialogsAnchor("   ", "/fallback"); got != "/fallback" {
		t.Errorf("blank config: got %q, want the fallback", got)
	}
}

// TestCanRebuild checks the toolchain detection of a dev-script restart.
func TestCanRebuild(t *testing.T) {
	// Without the dev script there is no rebuild, whatever the toolchain is.
	empty := t.TempDir()
	t.Setenv("GO", "go")
	if canRebuild(empty) {
		t.Error("canRebuild without scripts/dev.sh = true")
	}

	// With the dev script and an explicit GO, the rebuild is possible.
	script := t.TempDir()
	if err := os.MkdirAll(filepath.Join(script, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(script, "scripts", "dev.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !canRebuild(script) {
		t.Error("canRebuild with scripts/dev.sh and GO = false")
	}

	// With the dev script and the private toolchain, and no GO anywhere.
	private := t.TempDir()
	if err := os.MkdirAll(filepath.Join(private, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(private, "scripts", "dev.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(private, ".toolchain", "go", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO", "")
	if !canRebuild(private) {
		t.Error("canRebuild with scripts/dev.sh and .toolchain = false")
	}
}

// TestBannerLine checks the stamped start line, including the empty stamp of
// a test build.
func TestBannerLine(t *testing.T) {
	if got := bannerLine("dev"); !strings.Contains(got, "контур: dev") {
		t.Errorf("bannerLine(dev) = %q", got)
	}
	savedVersion, savedCommit := version, commit
	version, commit = "", ""
	defer func() { version, commit = savedVersion, savedCommit }()
	if got := bannerLine(""); got != "Agentum dev (none) | контур: stable" {
		t.Errorf("bannerLine(empty stamp) = %q", got)
	}
}

// TestPickWindow checks the window decision: the private app window runs only
// when it is not browser mode, the fresh profile exists, and a Chromium-family
// browser is installed; every other answer is the system browser fallback.
func TestPickWindow(t *testing.T) {
	profile := &appwindow.Profile{Dir: t.TempDir()}
	found := appwindow.Browser{Name: "Chrome", Path: "/bin/chrome"}
	missing := appwindow.Browser{}

	if !pickWindow(false, profile, found) {
		t.Error("the private window should run with a profile and a browser")
	}
	if pickWindow(true, profile, found) {
		t.Error("browser mode must not open the app window")
	}
	if pickWindow(false, nil, found) {
		t.Error("without a profile the app window must not run")
	}
	if pickWindow(false, profile, missing) {
		t.Error("without a browser the app window must not run")
	}
}
