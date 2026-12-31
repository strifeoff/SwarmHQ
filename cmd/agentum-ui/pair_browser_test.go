package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentum/internal/gateway"
	"agentum/internal/mesh"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

func TestJoinBrowser(t *testing.T) {
	browser := os.Getenv("AGENTUM_TEST_BROWSER")
	if browser == "" {
		t.Skip("set AGENTUM_TEST_BROWSER")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME", "CODEX_HOME"} {
		t.Setenv(key, dir)
	}
	store, err := gateway.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := gateway.Principal{Kind: "node", ID: "pc1", Group: "home"}
	key, err := store.Change(p, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetOwner(p); err != nil {
		t.Fatal(err)
	}
	h := gateway.New(store).Handler()
	server := httptest.NewServer(h)
	defer server.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/node/pair/invite", strings.NewReader(`{"mode":"node"}`))
	req.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var invite mesh.PairState
	if json.Unmarshal(w.Body.Bytes(), &invite) != nil || invite.Code == "" {
		t.Fatal("missing invitation")
	}
	path := filepath.Join(dir, "settings.json")
	if err = os.WriteFile(path, []byte(`{"providers":[{"name":"Cloud","endpoint":"https://cloud.invalid/v1","models":["test"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, out, options{config: path, workspace: dir, addr: "127.0.0.1:0", noOpen: true})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	link := waitForLine(t, out, func(l string) bool { return strings.HasPrefix(l, "http://127.0.0.1:") })
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(browser), chromedp.UserDataDir(filepath.Join(dir, "browser")), remote.WebSocket)
	alloc, stop := chromedp.NewExecAllocator(ctx, opts...)
	defer stop()
	session, end := chromedp.NewContext(alloc)
	defer end()
	test, timeout := context.WithTimeout(session, 20*time.Second)
	defer timeout()
	css := func(sel string) chromedp.CSS { return chromedp.CSS(sel) }
	if err = chromedp.Do(test, chromedp.Navigate(strings.TrimSpace(link)), chromedp.WaitVisible(css("#settings-open")), chromedp.Click(css("#settings-open")), chromedp.WaitVisible(css("#tab-network")), chromedp.Click(css("#tab-network")),
		chromedp.Poll[chromedp.Void](`document.querySelector('#net-join-form').open && document.querySelector('#net-join-name').value && document.querySelector('#net-join-code').checkVisibility()?{}:false`),
		chromedp.WaitVisible(css("#net-join-url")), chromedp.WaitVisible(css("#net-join-code")),
		chromedp.Evaluate[chromedp.Void](`(()=>{document.querySelector('#net-join-url').value='';return {}})()`),
		chromedp.Click(css("#net-join-url")), chromedp.SendKeys(css("#net-join-url"), server.URL), chromedp.Click(css("#net-join-code")), chromedp.SendKeys(css("#net-join-code"), invite.Code), chromedp.Click(css("#net-join")),
		chromedp.WaitVisible(css("#net-discover")), chromedp.Poll[chromedp.Void](`document.querySelector('#net-identity').textContent.includes('pc-')&&!document.querySelector('#net-join-code').value&&document.querySelector('#net-owner').hidden&&document.querySelector('#net-manual').hidden?{}:false`)); err != nil {
		t.Fatal(err)
	}
}
