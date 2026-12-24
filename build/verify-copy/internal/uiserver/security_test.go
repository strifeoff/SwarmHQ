package uiserver

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// readAllAndClose reads a response body and closes it.
func readAllAndClose(resp *http.Response) string {
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	return string(data)
}

// TestGuardRejectsForeignRequests covers the protection against a page from
// another origin and against DNS rebinding: a foreign Host, a foreign Origin, a
// cross-site request, and a missing or wrong session token.
func TestGuardRejectsForeignRequests(t *testing.T) {
	f := newFixture(t, nil, nil)
	type probe struct {
		name   string
		header [2]string // header name and value, empty name means none
		path   string
		token  string
		want   int
	}
	probes := []probe{
		{"чужой Host", [2]string{"", ""}, "/api/slots", f.token, http.StatusMisdirectedRequest},
		{"чужой Origin", [2]string{"Origin", "http://evil.example"}, "/api/slots", f.token, http.StatusForbidden},
		{"Origin null", [2]string{"Origin", "null"}, "/api/slots", f.token, http.StatusForbidden},
		{"чужой сайт", [2]string{"Sec-Fetch-Site", "cross-site"}, "/api/slots", f.token, http.StatusForbidden},
		{"без токена", [2]string{"", ""}, "/api/slots", "", http.StatusUnauthorized},
		{"чужой токен", [2]string{"", ""}, "/api/slots", "нет", http.StatusUnauthorized},
		{"свой Origin", [2]string{"Origin", "http://" + hostOf(f.http.URL)}, "/api/slots", f.token, http.StatusOK},
		{"токен в запросе", [2]string{"", ""}, "/api/slots?token=" + f.token, f.token, http.StatusOK},
	}
	for _, p := range probes {
		t.Run(p.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, f.http.URL+p.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if p.name == "чужой Host" {
				req.Host = "evil.example"
			}
			if p.token != "" || p.name == "свой токен" {
				req.Header.Set("X-Agentum-Token", p.token)
			}
			if p.header[0] != "" {
				req.Header.Set(p.header[0], p.header[1])
			}
			resp, err := f.http.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != p.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, p.want)
			}
		})
	}
}

// hostOf takes the host:port part of a test server URL.
func hostOf(url string) string {
	return strings.TrimPrefix(url, "http://")
}

// TestIsLoopback checks the Host guard on its own.
func TestIsLoopback(t *testing.T) {
	for _, host := range []string{"127.0.0.1:8080", "127.0.0.1", "localhost:3000", "LOCALHOST", "[::1]:9", "::1"} {
		if !IsLoopback(host) {
			t.Errorf("IsLoopback(%q) = false", host)
		}
	}
	for _, host := range []string{"", "evil.example", "192.168.0.5:8080", "127.0.0.1.evil.example", "localhost.evil"} {
		if IsLoopback(host) {
			t.Errorf("IsLoopback(%q) = true", host)
		}
	}
}

// TestStaticFiles serves the embedded front end and refuses everything else
// without ever redirecting.
func TestStaticFiles(t *testing.T) {
	f := newFixture(t, nil, nil)
	for _, test := range []struct {
		path        string
		contentType string
	}{
		{"/", "text/html; charset=utf-8"},
		{"/index.html", "text/html; charset=utf-8"},
		{"/app.js", "text/javascript; charset=utf-8"},
		{"/style.css", "text/css; charset=utf-8"},
	} {
		req, err := http.NewRequest(http.MethodGet, f.http.URL+test.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := f.http.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body := readAllAndClose(resp)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status = %d", test.path, resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Type"); got != test.contentType {
			t.Errorf("%s: content type = %q, want %q", test.path, got, test.contentType)
		}
		// The front end changes with every build, so a stale copy in the browser
		// is a broken interface: an old stylesheet against a new page leaves the
		// panels without their rules.
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: cache-control = %q, want %q", test.path, got, "no-store")
		}
		if resp.Header.Get("Location") != "" {
			t.Errorf("%s: the server redirected", test.path)
		}
		if test.path == "/" && !strings.Contains(body, "Agentum") {
			t.Errorf("%s: unexpected body %q", test.path, body)
		}
	}
	for _, path := range []string{"/nope.js", "/../etc/passwd", "/dist/app.js"} {
		status, _ := f.get(t, path)
		if status != http.StatusBadRequest && status != http.StatusNotFound {
			t.Errorf("%s: status = %d, want a refusal", path, status)
		}
	}
	req, err := http.NewRequest(http.MethodPost, f.http.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := f.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /: status = %d, want 405", resp.StatusCode)
	}
}

// TestSecurityHeaders checks the headers every response carries.
func TestSecurityHeaders(t *testing.T) {
	f := newFixture(t, nil, nil)
	req, err := http.NewRequest(http.MethodGet, f.http.URL+"/api/info", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Agentum-Token", f.token)
	resp, err := f.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
		t.Errorf("Content-Security-Policy = %q", got)
	}
}

// TestNewRequiresAProject checks that the server refuses to start empty.
func TestNewRequiresAProject(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Error("New accepted an empty project")
	}
}
