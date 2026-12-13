package webui_test

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"agentum/webui"
)

// elPattern matches the el("name") lookups of the front end.
var elPattern = regexp.MustCompile(`el\("([a-z][a-z0-9-]*)"\)`)

// TestAssetsCarryTheInterface checks that the embedded front end really holds
// the three files the server serves, and that they are not empty stubs.
func TestAssetsCarryTheInterface(t *testing.T) {
	assets := webui.Assets()
	for _, name := range []string{"index.html", "app.js", "style.css"} {
		data, err := fs.ReadFile(assets, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(data) < 32 {
			t.Errorf("%s holds only %d bytes", name, len(data))
		}
	}
	if got := strings.Join(webui.Files(), ","); !strings.Contains(got, "index.html") {
		t.Errorf("Files() = %q", got)
	}
}

// TestIndexWiresTheScript checks the page against the script: every element the
// script looks up by id must exist in the markup, and the assets must be linked
// the way the server serves them.
func TestIndexWiresTheScript(t *testing.T) {
	page, script := read(t, "index.html"), read(t, "app.js")
	for _, want := range []string{`lang="ru"`, `href="/style.css"`, `src="/app.js"`} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html misses %q", want)
		}
	}
	// Every id the script reaches for by name must be in the markup, so a
	// missing or renamed element fails here instead of failing silently in the
	// browser.
	for _, id := range elIds(script) {
		if !strings.Contains(page, `id="`+id+`"`) {
			t.Errorf("app.js looks up #%s, which index.html does not define", id)
		}
	}
	// The front end must not need a bundler: no external hosts, no imports.
	for _, banned := range []string{"https://", "http://", "import ", "require("} {
		if strings.Contains(page, banned) {
			t.Errorf("index.html references %q", banned)
		}
	}
}

// read returns one embedded asset.
func read(t *testing.T, name string) string {
	t.Helper()
	data, err := fs.ReadFile(webui.Assets(), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// elIds collects the identifiers the script passes to its el() helper.
func elIds(script string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, match := range elPattern.FindAllStringSubmatch(script, -1) {
		if !seen[match[1]] {
			seen[match[1]] = true
			ids = append(ids, match[1])
		}
	}
	return ids
}
