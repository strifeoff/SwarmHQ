package main

import (
	"agentum/internal/gateway"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

// Exercise the actual embedded UI without touching a real user profile or model.
func TestCloudBrowser(t *testing.T) {
	browser := os.Getenv("AGENTUM_TEST_BROWSER")
	if browser == "" {
		t.Skip("set AGENTUM_TEST_BROWSER for browser integration")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(key, dir)
	}
	t.Setenv("AGENTUM_CLOUD_TEST_KEY", "private-fake-key")
	store, err := gateway.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	primary := gateway.Principal{Kind: "node", ID: "test", Group: "home"}
	nodeKey, err := store.Change(primary, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetOwner(primary); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(gateway.New(store).Handler())
	defer server.Close()
	if err := os.MkdirAll(filepath.Join(dir, ".agentum"), 0700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	names := []string{}
	for i := range 493 {
		names = append(names, fmt.Sprintf("demo-%d", i))
	}
	models, _ := json.Marshal(names)
	if err := os.WriteFile(filepath.Join(dir, ".agentum", "chatgpt-auth.json"), []byte(`{"access_token":"fake-login","account_id":"test-owner"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(fmt.Sprintf(`{"providers":[{"name":"Cloud","apiKeyEnv":"AGENTUM_CLOUD_TEST_KEY","endpoint":"https://cloud.invalid/v1","models":%s},{"name":"ChatGPT","auth":"chatgpt","models":["demo"]}]}`, models)), 0600); err != nil {
		t.Fatal(err)
	}
	conf := fmt.Sprintf(`{"mode":"node","url":%q,"nodeKey":%q,"device":"test","limit":1,"routing":{"max":1,"preference":"баланс"}}`, server.URL, nodeKey)
	networkFile := filepath.Join(dir, ".agentum", "network.json")
	if err := os.WriteFile(networkFile, []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, out, options{config: settings, workspace: dir, addr: "127.0.0.1:0", noOpen: true})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	link := waitForLine(t, out, func(l string) bool { return strings.HasPrefix(l, "http://127.0.0.1:") })
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(browser), chromedp.UserDataDir(filepath.Join(dir, "browser")), remote.WebSocket)
	a, stop := chromedp.NewExecAllocator(ctx, opts...)
	defer stop()
	session, closeTab := chromedp.NewContext(a)
	defer closeTab()
	test, timeout := context.WithTimeout(session, 24*time.Second)
	defer timeout()
	step := func(name string, actions ...chromedp.Action[chromedp.Void]) {
		t.Helper()
		if err := chromedp.Do(test, actions...); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	css := func(sel string) chromedp.CSS { return chromedp.CSS(sel) }
	poll := func(expr string) chromedp.Action[chromedp.Void] {
		return chromedp.Poll[chromedp.Void]("(" + expr + ") ? {} : false")
	}
	folder := filepath.Join(dir, "project-demo")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	step("open", chromedp.Navigate(strings.TrimSpace(link)), chromedp.WaitVisible(css("#projects .add")))
	step("add folder", chromedp.Click(css("#projects .add")), chromedp.WaitVisible(css("#project-path")), chromedp.SendKeys(css("#project-path"), folder), chromedp.Click(css("#project-add-confirm")), chromedp.WaitVisible(css(".project-forget[aria-label$='project-demo']")))
	step("forget folder", chromedp.Click(css(".project-forget[aria-label$='project-demo']")), chromedp.WaitVisible(css("#confirm-yes")), chromedp.Click(css("#confirm-yes")), poll("!document.querySelector(\".project-forget[aria-label$='project-demo']\")"))
	if _, err := os.Stat(folder); err != nil {
		t.Fatal("missing folder", err)
	}
	step("separate tool and answer", chromedp.Evaluate[chromedp.Void](`(() => {
	  const msg = {text:'',textNode:document.createTextNode('')};
	  applyFrame(msg,{event:'tool',payload:{name:'list_models'}});
	  applyFrame(msg,{event:'tool',payload:{name:'list_nodes'}});
	  applyFrame(msg,{event:'delta',payload:{text:'Answer'}});
	  applyFrame(msg,{event:'delta',payload:{text:'!'}});
	  if(!msg.text.endsWith('list_nodes\nAnswer!'))throw Error('tool separator');return {};
	})()`))
	step("settings", chromedp.WaitVisible(css("#settings-open")), chromedp.Click(css("#settings-open")), chromedp.WaitVisible(css("#tab-network")), chromedp.Click(css("#tab-network")), chromedp.WaitVisible(css("#net-cloud-search")))
	step("invite device", chromedp.WaitVisible(css("#net-invite")), chromedp.Click(css("#net-invite")), chromedp.WaitVisible(css("#net-code")), poll("document.querySelector('#net-code').textContent.startsWith('AGTM-')"))
	step("cancel invitation", chromedp.Click(css("#net-cancel")), chromedp.WaitNotVisible(css("#net-code")))
	step("Claude client tools", chromedp.WaitReady(css("#net-cloud-list .net-share")), chromedp.Evaluate[chromedp.Void](`(() => {
	  const saved=cloudView;
	  drawCloud({...saved,claudeInstalled:true,personalModels:[{id:'ClaudeCode/sonnet',tools:true,cloud:true}]});
	  const box=document.querySelector('#net-personal-list .net-share');
	  box.querySelector('input').click();
	  const [tools,vision]=box.querySelectorAll('.net-grid input[type=checkbox]');
	  const ok=tools.checked&&!tools.disabled&&vision.disabled&&!vision.checked&&box.readShare().tools;
	  tools.click();
	  const disabled=!box.readShare().tools;
	  drawCloud(saved);
	  if(!ok||!disabled)throw Error('Claude tools toggle');return {};
	})()`))
	step("search", chromedp.SendKeys(css("#net-cloud-search"), "demo-492"), poll("document.querySelectorAll('#net-cloud-list .net-share:not([hidden])').length===1"))
	step("grant", chromedp.Click(css("#net-cloud-list .net-share:not([hidden]) input[type=checkbox]")), chromedp.WaitVisible(css(".net-grant input[type=text]")), chromedp.SendKeys(css(".net-grant input[type=text]"), "pc2"), chromedp.Sleep(800*time.Millisecond))
	check := func(want bool) {
		t.Helper()
		raw, err := os.ReadFile(networkFile)
		if err != nil || strings.Contains(string(raw), "private-fake-key") || strings.Contains(string(raw), "Cloud/demo-492") != want {
			t.Fatal("unexpected saved access rules")
		}
	}
	check(false)
	step("save", chromedp.Click(css("#net-cloud-apply")), poll("document.querySelector('#net-cloud-apply').disabled && document.querySelector('.net-grant input[type=text]')?.value==='pc2' && document.querySelector('.net-grant input[type=number]')?.value==='100000'"))
	check(true)
	step("personal", chromedp.Click(css("#net-personal-on")), chromedp.SendKeys(css("#net-personal-id"), "pc2"), chromedp.Click(css("#net-personal-list .net-share input[type=checkbox]")), chromedp.Sleep(800*time.Millisecond))
	checkPersonal := func(want bool) {
		t.Helper()
		raw, err := os.ReadFile(networkFile)
		if err != nil || strings.Contains(string(raw), "fake-login") || strings.Contains(string(raw), "test-owner") || strings.Contains(string(raw), "ChatGPT/demo") != want {
			t.Fatal("unexpected saved personal access")
		}
	}
	checkPersonal(false)
	step("apply personal", chromedp.Click(css("#net-cloud-apply")), poll("document.querySelector('#net-cloud-apply').disabled && document.querySelector('#net-personal-on').checked && document.querySelector('#net-personal-id').value==='pc2'"))
	checkPersonal(true)
	check(true)
	step("revoke", chromedp.Click(css(".net-grant button")), chromedp.Click(css("#net-cloud-apply")), poll("document.querySelector('#net-cloud-apply').disabled && !document.querySelector('.net-grant')"))
	check(false)
	checkPersonal(true)
	step("revoke personal", chromedp.Click(css("#net-personal-on")), chromedp.Click(css("#net-cloud-apply")), poll("document.querySelector('#net-cloud-apply').disabled && !document.querySelector('#net-personal-on').checked"))
	checkPersonal(false)
}
