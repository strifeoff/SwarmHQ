package uiserver

import (
	"encoding/json"
	"strings"
	"testing"

	"agentum/internal/core"
	"agentum/internal/tools/builtin"
	"agentum/internal/tools/web"
)

// toolEntry is one row of the /api/tools catalog.
type toolEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Internet    bool   `json:"internet"`
	Group       string `json:"group"`
}

// TestToolsCatalog checks that the catalog lists the pool of the run with its
// groups and the internet flag, and that a run without a pool lists nothing.
func TestToolsCatalog(t *testing.T) {
	pool := core.NewToolRegistry()
	for _, tool := range []core.Tool{web.NewSearch(), web.NewFetch(), builtin.NewEcho()} {
		if err := pool.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	f := newFixtureSettings(t, nil, pool, "")

	status, body := f.get(t, "/api/tools")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var got struct {
		Tools []toolEntry `json:"tools"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	byName := map[string]toolEntry{}
	for _, tool := range got.Tools {
		byName[tool.Name] = tool
	}
	search, ok := byName["web_search"]
	if !ok {
		t.Fatalf("the catalog misses web_search: %s", body)
	}
	if !search.Internet || search.Group != "web" || search.Description == "" {
		t.Errorf("web_search = %+v", search)
	}
	if fetch := byName["web_fetch"]; !fetch.Internet || fetch.Group != "web" {
		t.Errorf("web_fetch = %+v", fetch)
	}
	if echo := byName["echo"]; echo.Group != "other" || echo.Internet {
		t.Errorf("echo = %+v", echo)
	}

	// A run without a pool simply lists no tools.
	empty := newFixture(t, nil, nil)
	status, body = empty.get(t, "/api/tools")
	if status != 200 || !strings.Contains(body, `"tools":[]`) {
		t.Errorf("empty pool: %d %s", status, body)
	}
}

// TestToolsGuarded checks that the catalog sits behind the session token.
func TestToolsGuarded(t *testing.T) {
	f := newFixture(t, nil, nil)
	resp, err := f.http.Client().Get(f.http.URL + "/api/tools")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("status without a token = %d, want 401", resp.StatusCode)
	}
}
