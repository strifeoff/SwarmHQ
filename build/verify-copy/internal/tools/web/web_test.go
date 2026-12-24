package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ddgPage is a slice of the DuckDuckGo HTML page the parser understands.
const ddgPage = `<!doctype html><html><body>
<div class="result"><h2><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fone&amp;rut=abc">Первый <b>заголовок</b></a></h2>
<a class="result__snippet" href="#">Фрагмент первого &amp; результата</a></div>
<div class="result"><h2><a rel="nofollow" class="result__a" href="https://example.org/two">Второй заголовок</a></h2>
<a class="result__snippet" href="#">Фрагмент второго</a></div>
</body></html>`

// TestSearchParsesResults checks the search tool against a local stand-in of
// the DuckDuckGo page: the redirect links resolve, the markup is stripped, and
// the limit is honoured.
func TestSearchParsesResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("q"); got != "agentum" {
			t.Errorf("query = %q", got)
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("the request has no User-Agent")
		}
		fmt.Fprint(w, ddgPage)
	}))
	defer srv.Close()

	s := NewSearch()
	s.searchURL = srv.URL + "/html/?q="
	out, err := s.Run(context.Background(), json.RawMessage(`{"query":"agentum"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Первый заголовок", "https://example.com/one", "Фрагмент первого & результата", "Второй заголовок", "https://example.org/two"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}

	// The limit keeps the second hit away.
	out, err = s.Run(context.Background(), json.RawMessage(`{"query":"agentum","limit":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Второй") {
		t.Errorf("limit ignored:\n%s", out)
	}
}

// TestSearchRefusals checks the empty query and the error page.
func TestSearchRefusals(t *testing.T) {
	s := NewSearch()
	if _, err := s.Run(context.Background(), json.RawMessage(`{"query":"  "}`)); err == nil {
		t.Error("an empty query was accepted")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	s.searchURL = srv.URL + "/?q="
	if _, err := s.Run(context.Background(), json.RawMessage(`{"query":"x"}`)); err == nil {
		t.Error("an error page was accepted")
	}
}

// TestSearchInternetFlag checks that the tools report themselves as internet
// tools, so a project policy can refuse them.
func TestSearchInternetFlag(t *testing.T) {
	if !NewSearch().Internet() || !NewFetch().Internet() {
		t.Error("the web tools do not report Internet()")
	}
}

// TestFetchExtractsText checks the page reader: the title and the text survive,
// the script and style bodies do not.
func TestFetchExtractsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Страница</title><style>p{color:red}</style></head>
<body><script>var x = 1;</script><p>Текст &amp; смысл</p></body></html>`)
	}))
	defer srv.Close()

	out, err := NewFetch().Run(context.Background(), json.RawMessage(fmt.Sprintf(`{"url":%q}`, srv.URL)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Страница", "Текст & смысл"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	for _, banned := range []string{"color:red", "var x = 1;"} {
		if strings.Contains(out, banned) {
			t.Errorf("output keeps %q:\n%s", banned, out)
		}
	}
}

// TestFetchRefusals checks the scheme guard and the error page.
func TestFetchRefusals(t *testing.T) {
	f := NewFetch()
	if _, err := f.Run(context.Background(), json.RawMessage(`{"url":"ftp://example.com"}`)); err == nil {
		t.Error("a non-http scheme was accepted")
	}
	if _, err := f.Run(context.Background(), json.RawMessage(`{"url":""}`)); err == nil {
		t.Error("an empty url was accepted")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusNotFound)
	}))
	defer srv.Close()
	if _, err := f.Run(context.Background(), json.RawMessage(fmt.Sprintf(`{"url":%q}`, srv.URL))); err == nil {
		t.Error("an error page was accepted")
	}
}
