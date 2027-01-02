package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

// No external model or npm registry. A real npm file dependency is installed,
// the first test fails, the second run catches a browser error, the third passes.
func TestDevelopmentBrowser(t *testing.T) {
	runDevelopmentBrowser(t, false, "")
}

func TestRecoveryBrowser(t *testing.T) {
	runDevelopmentBrowser(t, true, "")
}

func TestClaudeDevelopmentBrowser(t *testing.T) {
	runDevelopmentBrowser(t, false, "ClaudeCode/sonnet")
}

func TestChatGPTDevelopmentBrowser(t *testing.T) {
	runDevelopmentBrowser(t, false, "MyGPT/demo")
}

func runDevelopmentBrowser(t *testing.T, recoverReview bool, model string) {
	clientTools := model != ""
	chatGPT := model == "MyGPT/demo"
	specialty := ""
	if chatGPT {
		specialty = "agentum-chatgpt"
	}
	browser := os.Getenv("AGENTUM_TEST_BROWSER")
	if browser == "" {
		t.Skip("set AGENTUM_TEST_BROWSER for browser integration")
	}
	dir := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME", "CODEX_HOME"} {
		t.Setenv(key, dir)
	}
	var fix atomic.Int32
	var permissionRequests, desktopRuns atomic.Int32
	var plans, workers, reviews, formats atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if clientTools && r.URL.Path == "/api/nodes" {
			fmt.Fprintf(w, `[{"id":"pc1","name":"PC1","limit":1,"online":true,"models":[{"id":%q,"specialty":%q,"tools":true,"cloud":true}]}]`, model, specialty)
			return
		}
		if clientTools && r.Method == "GET" {
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, "pc1/"+model)
			return
		}
		if r.Method == "GET" {
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
			return
		}
		var in struct {
			Messages []struct {
				Content string
				Role    string
			}
			Tools []struct{ Function struct{ Name string } }
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) < 2 {
			http.Error(w, "invalid", 400)
			return
		}
		sys, prompt := in.Messages[0].Content, in.Messages[len(in.Messages)-1].Content
		var reply string
		switch {
		case strings.Contains(sys, "Ты оркестратор Agentum"):
			var msg struct{ Request string }
			if json.Unmarshal([]byte(prompt), &msg) != nil {
				t.Error("wrong director input")
			}
			switch msg.Request {
			case "Проверка разрешения", "Проверка отказа":
				permissionRequests.Add(1)
				reply = `{"action":"request_permission","permission":"desktop","text":"Нужен доступ к ПК"}`
			case "Проверь поиск":
				reply = `{"action":"use_tools"}`
			case "Как работает index.html?":
				reply = `{"action":"inspect_project"}`
			case "Измени index.html":
				reply = `{"action":"quick_edit"}`
			case "Запусти тесты":
				reply = `{"action":"run_checks"}`
			default:
				reply = `{"action":"create_plan","scope":"new"}`
			}
		case strings.Contains(sys, "Работай как один агент") && strings.Contains(prompt, "Проверка разрешения"):
			desktopRuns.Add(1)
			if len(in.Tools) != 1 || in.Tools[0].Function.Name != "computer" {
				t.Error("wrong desktop tools")
			}
			reply = "Управление предоставлено тестовой роли"
		case strings.Contains(sys, "Работай как один агент") && strings.Contains(prompt, "Проверка расписания"):
			if len(in.Tools) > 0 || strings.Contains(prompt, "library_reference") || strings.Contains(prompt, "untouched") {
				t.Error("unexpected background access")
			}
			reply = "Расписание отработало"
		case strings.Contains(sys, "Работай как один агент") && strings.Contains(prompt, "Проверь поиск"):
			if !strings.Contains(prompt, "memory-fixture") {
				t.Error("missing approved memory")
			}
			names := map[string]bool{}
			for _, v := range in.Tools {
				names[v.Function.Name] = true
			}
			if len(names) != 2 || !names["web_fetch"] || !names["web_search"] {
				t.Errorf("web tools %v", names)
			}
			reply = "Инструменты поиска доступны"
		case strings.Contains(sys, "Работай как один агент"):
			if !strings.Contains(prompt, "untouched") || len(in.Tools) != 0 {
				t.Error("wrong consultation snapshot/tools")
			}
			reply = "Разбор исходника"
		case strings.Contains(sys, "Выполни указанное поручение") && strings.Contains(prompt, "Измени index.html"):
			reply = `{"result":"Новый заголовок","changes":[{"path":"index.html","content":"<!doctype html><h1>Updated</h1>"}]}`
		case strings.Contains(sys, "Ты Прораб"):
			if chatGPT {
				found := false
				for _, tool := range in.Tools {
					if tool.Function.Name == "ssh_command" {
						found = true
					}
				}
				if !found {
					t.Error("missing SSH on plan")
				}
			}
			plans.Add(1)
			reply = `{"summary":"Тест проекта","question":"","tasks":[{"id":"app","agent":"chat-0","prompt":"Создать приложение","depends":[],"priority":1,"criteria":"Работает"}]}`
		case strings.Contains(sys, "Выполни указанное поручение"):
			if clientTools {
				names := map[string]bool{}
				for _, tool := range in.Tools {
					names[tool.Function.Name] = true
				}
				if !names["write_file"] || !names["run_command"] || !names["read_file"] {
					t.Error("missing client tools")
					http.Error(w, "denied", 400)
					return
				}
				send := func(id, name, arguments string) {
					w.Header().Set("Content-Type", "application/json")
					quoted, _ := json.Marshal(arguments)
					fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[{"id":"%s","type":"function","function":{"name":"%s","arguments":%s}}]}}]}`, id, name, quoted)
				}
				if in.Messages[len(in.Messages)-1].Role != "tool" {
					send("call1", "write_file", `{"path":"index.js","content":"console.log('client-probe')"}`)
					return
				}
				if strings.Contains(prompt, "Записано index.js") {
					send("call2", "run_command", `{"command":"node index.js"}`)
					return
				}
				if !strings.Contains(prompt, "client-probe") {
					t.Errorf("client command failed %.250s", prompt)
				}
			}
			workers.Add(1)
			files := map[string]string{
				"package.json":             `{"name":"agentum-fixture","version":"1.0.0","dependencies":{"local-value":"file:./local-value"},"scripts":{"build":"node build.js","test":"node test.js"}}`,
				"local-value/package.json": `{"name":"local-value","version":"1.0.0","main":"index.js"}`,
				"local-value/index.js":     "module.exports=1",
				"test.js":                  `if(require('local-value')!==2)throw Error('Incorrect value from local-value/index.js')`,
				"build.js":                 `const fs=require('fs');fs.mkdirSync('dist',{recursive:true});fs.copyFileSync('index.html','dist/index.html')`,
				"index.html":               `<!doctype html><h1>Agentum test</h1><script>throw Error('broken-browser')</script>`,
			}
			var changes []map[string]string
			for name, content := range files {
				changes = append(changes, map[string]string{"path": name, "content": content})
			}
			data, _ := json.Marshal(map[string]any{"result": "Созданы файлы", "changes": changes})
			reply = string(data)
		case strings.Contains(sys, "Исправь сбой"):
			var diag struct{ Diagnostic string }
			json.Unmarshal([]byte(prompt), &diag)
			switch fix.Add(1) {
			case 1:
				if !strings.Contains(diag.Diagnostic, "Incorrect value") {
					t.Errorf("missing test error: %.1000s", diag.Diagnostic)
				}
				reply = `{"result":"Исправлен модуль","edits":[{"path":"local-value/index.js","old":"exports=1","new":"exports=2"}]}`
			case 2:
				if !strings.Contains(diag.Diagnostic, "broken-browser") {
					t.Errorf("missing browser error: %.1000s", diag.Diagnostic)
				}
				reply = `{"result":"Исправлена страница","changes":[{"path":"index.html","content":"<!doctype html><h1>Ready</h1>"}]}`
			default:
				t.Errorf("unexpected repair %.800s", diag.Diagnostic)
				reply = `{"result":"stop"}`
			}
		case strings.Contains(sys, "Исправь только формат"):
			formats.Add(1)
			if strings.Contains(prompt, "local-value") || !strings.Contains(prompt, "FORMAT_SAMPLE") || !strings.Contains(prompt, "error") {
				t.Error("format retry contained project or missed failed answer")
			}
			reply = "FORMAT_SAMPLE still invalid <b>test</b>"
		case strings.Contains(sys, "Проведи приёмку"):
			if reviews.Add(1) == 1 && recoverReview {
				reply = "FORMAT_SAMPLE original"
				break
			}
			if !strings.Contains(prompt, "npm run test") || !strings.Contains(prompt, "при загрузке ошибок") {
				t.Error("review has no verification log")
			}
			reply = "Итог\n```json\n" + `{"report":"Проверки пройдены","accepted":true}` + "\n```"
		default:
			t.Error("unexpected model prompt")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		data, _ := json.Marshal(reply)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%s}}]}`, data)
	}))
	defer host.Close()
	if err := os.Mkdir(filepath.Join(dir, ".agentum"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		".agentum/notify.json": `{"enabled":false}`,
		"settings.json":        fmt.Sprintf(`{"model":"test/demo","providers":[{"name":"test","endpoint":%q,"models":["demo"]}]}`, host.URL+"/v1"),
		"roles.json":           `{"version":1,"roles":[{"name":"Прораб","model":"test/demo","main":true}]}`,
		"index.html":           "untouched",
	} {
		if clientTools && name == "roles.json" {
			body = strings.ReplaceAll(body, "test/demo", "Network/pc1/"+model)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if clientTools {
		conf := fmt.Sprintf(`{"mode":"client","url":%q,"clientKey":"ag_client_test","device":"test","limit":1,"routing":{"max":1,"preference":"баланс"}}`, host.URL)
		if err := os.WriteFile(filepath.Join(dir, ".agentum", "network.json"), []byte(conf), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, out, options{config: filepath.Join(dir, "settings.json"), workspace: dir, addr: "127.0.0.1:0", noOpen: true})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	link := waitForLine(t, out, func(s string) bool { return strings.HasPrefix(s, "http://127.0.0.1:") })
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(browser), chromedp.UserDataDir(filepath.Join(dir, ".browser")), remote.WebSocket)
	alloc, stop := chromedp.NewExecAllocator(ctx, opts...)
	defer stop()
	session, closeTab := chromedp.NewContext(alloc)
	defer closeTab()
	test, timeout := context.WithTimeout(session, 68*time.Second)
	defer timeout()
	css := func(s string) chromedp.CSS { return chromedp.CSS(s) }
	if err := chromedp.Do(test, chromedp.EmulateViewport(1480, 1000)); err != nil {
		t.Fatal(err)
	}
	if err := chromedp.Do(test, chromedp.Navigate(strings.TrimSpace(link)), chromedp.WaitVisible(css("#roles .role-card.main")), chromedp.WaitVisible(css("#dev-library"))); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" && !clientTools && !recoverReview {
		if err := chromedp.Do(test,
			chromedp.Click(css("#roles .add")), chromedp.Click(css("#role-desktop")),
			chromedp.WaitVisible(css("#integration-body select")),
			chromedp.Click(css("#integration-body input[type=checkbox]")),
			chromedp.Click(css("#integration-body button.primary")),
			chromedp.Click(css("#work-settings summary")), chromedp.WaitVisible(css("#dev-screen:checked")),
			chromedp.Click(css("#screen-settings")),
			chromedp.WaitVisible(css("#integration-body input:checked")),
			chromedp.Click(css("#integration-body button:last-child")),
			chromedp.WaitReady(css("#dev-screen:not(:checked)")),
			chromedp.WaitNotVisible(css("#integrations")),
			chromedp.Click(css("#prompt")),
		); err != nil {
			t.Fatal("desktop role settings", err)
		}
	}
	if chatGPT {
		if err := chromedp.Do(test, chromedp.Click(css("#roles .add")), chromedp.WaitVisible(css("#role-image")), chromedp.Click(css("#role-ssh")), chromedp.SendKeys(css(".ssh-fields input[placeholder='server.example.org']"), "example.invalid"), chromedp.SendKeys(css(".ssh-fields input[placeholder='deploy']"), "tester"), chromedp.Click(css("#integration-body button.primary")), chromedp.Click(css("#ssh-consent"))); err != nil {
			t.Fatal(err)
		}
	}
	if clientTools {
		if err := chromedp.Do(test, chromedp.WaitReady(css("#chat-external:checked"))); err != nil {
			t.Fatal(err)
		}
	}
	planCtx, stopPlan := context.WithTimeout(test, 12*time.Second)
	defer stopPlan()
	if err := chromedp.Do(planCtx, chromedp.SendKeys(css("#prompt"), "Сделать приложение"), chromedp.Click(css("#send")), chromedp.WaitVisible(css(".dev-allow button"))); err != nil {
		detail, _ := chromedp.Run(test, chromedp.Evaluate[string](`[document.querySelector('#status')?.textContent, document.querySelector('.chat-run-state')?.textContent,document.querySelector('dialog[open]')?.id,document.querySelector('#send').disabled,document.querySelector('#prompt').value,document.body.innerText.slice(-650)].join(' / ')`))
		t.Fatal("plan", err, detail)
	}
	if chatGPT {
		if checked, e := chromedp.Run(test, chromedp.Evaluate[bool](`document.querySelector("#ssh-consent").checked`)); e != nil || checked {
			t.Fatal("SSH consent reused", e)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "Agentum-dev-*")); len(matches) > 0 {
		t.Fatal("ran before approval")
	}
	if clientTools {
		if matches, _ := filepath.Glob(filepath.Join(dir, "Agentum-worker-*")); len(matches) > 0 {
			t.Fatal("worker ran before consent")
		}
		if err := chromedp.Do(test, chromedp.Click(css(".dev-allow input[type=checkbox]"))); err != nil {
			t.Fatal(err)
		}
	}
	if recoverReview {
		if err := chromedp.Do(test, chromedp.Click(css(".chat-run-actions button")), chromedp.WaitVisible(css(".retry-review .review-tests button"))); err != nil {
			t.Fatal(err)
		}
		if matches, _ := filepath.Glob(filepath.Join(dir, "Agentum-dev-*")); len(matches) > 0 {
			t.Fatal("ran before local approval")
		}
		raw, e := chromedp.Run(test, chromedp.Evaluate[string](`document.querySelector('.retry-review .review-raw pre').textContent`))
		if e != nil || !strings.Contains(raw, "<b>test</b>") || formats.Load() != 1 {
			t.Fatal("missing raw diagnostic", raw, e)
		}
		if err := chromedp.Do(test, chromedp.Click(css(".retry-review .review-tests button")), chromedp.WaitNotPresent(css(".retry-review"))); err != nil {
			t.Fatal(err)
		}
	} else if err := chromedp.Do(test, chromedp.Click(css(".dev-allow button"))); err != nil {
		t.Fatal(err)
	}
	if chatGPT {
		// Use the real authenticated download route and CSP, without consuming
		// a subscription or relying on a local Codex installation.
		base, err := os.UserConfigDir()
		if err != nil || !strings.HasPrefix(base, dir) {
			t.Fatal("unexpected fixture profile", base, err)
		}
		images := filepath.Join(base, "Agentum", "images")
		if err = os.MkdirAll(images, 0700); err != nil {
			t.Fatal(err)
		}
		file, e := os.Create(filepath.Join(images, "11111111-2222-4333-8444-555555555555.png"))
		if e != nil {
			t.Fatal(e)
		}
		e = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 20, 20)))
		file.Close()
		if e != nil {
			t.Fatal(e)
		}
		if _, e = chromedp.Run(test, chromedp.Evaluate[bool](`void window.chatWorkflow.picture({el:document.querySelector('.msg'),imageRun:'11111111-2222-4333-8444-555555555555'});true`)); e != nil {
			t.Fatal(e)
		}
		imgCtx, stopImage := context.WithTimeout(test, 4*time.Second)
		defer stopImage()
		if e = chromedp.Do(imgCtx, chromedp.WaitVisible(css(".generated-picture img"))); e != nil {
			t.Fatal(e)
		}
	}
	var status string
	for i := 0; i < 95; i++ {
		time.Sleep(500 * time.Millisecond)
		status, _ = chromedp.Run(test, chromedp.Evaluate[string](`document.querySelector('.chat-run-state')?.textContent||""`))
		if status == "Результат готов к приёмке" || status == "Задача остановлена" || status == "Требуется доработка" {
			break
		}
	}
	if clientTools {
		if contents, err := os.ReadFile(filepath.Join(dir, "index.js")); err == nil {
			t.Fatal("modified original", len(contents))
		}
		if matches, _ := filepath.Glob(filepath.Join(dir, "Agentum-worker-*/index.js")); len(matches) != 1 {
			t.Fatal("worker files", matches, status)
		}
	}
	if plans.Load() != 1 || workers.Load() != 1 {
		t.Fatal("repeated accepted stage")
	}
	if status != "Результат готов к приёмке" || fix.Load() != 2 {
		info, _ := chromedp.Run(test, chromedp.Evaluate[string](`document.querySelector('.dev-panel')?.textContent+" "+document.querySelector('#status')?.textContent`))
		t.Fatalf("state=%s fix=%d %.2500s", status, fix.Load(), info)
	}
	if p := os.Getenv("AGENTUM_DEV_CAPTURE"); p != "" {
		_ = chromedp.Do(test, chromedp.Evaluate[chromedp.Void](`document.querySelector('.dev-panel').scrollIntoView({block:'start'})`))
		image, e := chromedp.Run(test, chromedp.FullScreenshot(95))
		if e == nil {
			os.WriteFile(p, image, 0600)
		}
	}
	path, err := chromedp.Run(test, chromedp.Text(css(".dev-path")))
	if err != nil || filepath.Dir(path) != dir {
		t.Fatal(path, err)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "Agentum-dev-*")); len(matches) != 3 {
		t.Fatalf("expected separate run directories, got %v", matches)
	}
	if err := chromedp.Do(test, chromedp.Click(css(".chat-run-actions button")), chromedp.WaitVisible(css(".dev-panel:not(.dev-allow)"))); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		status, _ = chromedp.Run(test, chromedp.Evaluate[string](`document.querySelector('.chat-run-state')?.textContent||""`))
		if status != "Результат готов к приёмке" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status != "Готово" {
		t.Fatal("release", status)
	}
	output, err := chromedp.Run(test, chromedp.Text(css(".web-preview .dev-path")))
	if err != nil || output != filepath.Join(path, "dist") {
		t.Fatal("verified output", output, err)
	}
	if err := chromedp.Do(test, chromedp.Click(css(".run-files .run-file-controls button")), chromedp.WaitVisible(css(".run-file-status.saved"))); err != nil {
		t.Fatal(err)
	}
	if clientTools {
		if files, _ := filepath.Glob(filepath.Join(dir, "Agentum-result-*/index.js")); len(files) != 1 {
			t.Fatal("missing tool writes in export")
		}
	}
	if copies, _ := filepath.Glob(filepath.Join(dir, "Agentum-result-*")); len(copies) != 1 {
		t.Fatal("copies", copies)
	}
	if !clientTools {
		poll := func(expr string) chromedp.Action[chromedp.Void] {
			return chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
				_, err := chromedp.Run(ctx, chromedp.Poll[bool](expr))
				return err
			})
		}
		if err := chromedp.Do(test,
			chromedp.Click(css("#dev-library")),
			chromedp.WaitVisible(css(".lib-section .lib-wait")),
			chromedp.Click(css(".lib-section button.primary")),
			chromedp.WaitVisible(css(".lib-section .lib-ok")),
			poll(`[...document.querySelectorAll('#integration-body button')].find(x=>x.textContent==='Память').click()||true`),
			poll(`[...document.querySelectorAll('#integration-body button')].some(x=>x.textContent==='+ Создать'&&(x.click()||true))`),
			chromedp.SendKeys(css(".lib-section input"), "Контекст"),
			chromedp.SendKeys(css(".lib-section textarea"), "memory-fixture"),
			chromedp.Click(css(".lib-section button.primary")),
			chromedp.WaitVisible(css(".lib-section .lib-wait")),
			chromedp.Click(css(".lib-section button.primary")),
			chromedp.WaitVisible(css(".lib-section .lib-ok")),
			poll(`[...document.querySelectorAll('#integration-body button')].find(x=>x.textContent==='Фоновые задания').click()||true`),
			chromedp.SendKeys(css(".lib-section textarea"), "Проверка расписания"),
			chromedp.Click(css(".lib-section input[type=checkbox]")),
			chromedp.Click(css(".lib-section button.primary")),
			poll(`document.querySelector('#integration-body').textContent.includes('Запусков 0')`),
			poll(`[...document.querySelectorAll('.lib-section button')].find(x=>x.textContent==='Запустить сейчас').click()||true`),
			poll(`document.querySelector('#integration-body').textContent.includes('Запусков 1')`),
			poll(`[...document.querySelectorAll('.lib-section button')].find(x=>x.textContent==='Последний ответ').click()||true`),
			poll(`document.querySelector('#integration-body').textContent.includes('Расписание отработало')`),
			poll(`[...document.querySelectorAll('.lib-section button')].find(x=>x.textContent==='Остановить').click()||true`),
			poll(`document.querySelector('.lib-section textarea')&&!document.querySelector('#integration-body').textContent.includes('Запусков 1')`),
			chromedp.Click(css("#integration-close")),
			chromedp.WaitReady(css("#dev-web:checked")),
			chromedp.SendKeys(css("#prompt"), "Проверь поиск"),
			chromedp.Click(css("#send")),
			poll(`document.body.innerText.includes("Инструменты поиска доступны")&&document.querySelector("#dev-web").checked&&!document.querySelector(".dev-single .flow-node")`)); err != nil {
			t.Fatal("web access", err)
		}
		if err := chromedp.Do(test, chromedp.SendKeys(css("#prompt"), "Как работает index.html?"), chromedp.Click(css("#send")), chromedp.WaitVisible(css(".dev-single .msg-body")), poll(`[...document.querySelectorAll('.dev-single')].at(-1)?.textContent.includes('Разбор исходника')`), chromedp.SendKeys(css("#prompt"), "Измени index.html"), chromedp.Click(css("#send")), chromedp.WaitVisible(css(".dev-allow button")), chromedp.Click(css(".dev-allow button")), poll(`document.body.innerText.includes('Применено в рабочей папке')`)); err != nil {
			info, _ := chromedp.Run(test, chromedp.Evaluate[string](`document.querySelector('#status').textContent+' '+[...document.querySelectorAll('.chat-run')].at(-1).innerText.slice(-700)`))
			t.Fatal("harness", err, info)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "index.html")); !strings.Contains(string(b), "Updated") {
			t.Fatal("no applied edit")
		}
		if err := chromedp.Do(test, poll(`[...document.querySelectorAll('.chat-run button')].find(x=>x.textContent==='Откатить изменения').click()||true`), chromedp.Click(css("#confirm-yes")), poll(`document.body.innerText.includes('Изменения отменены')`)); err != nil {
			t.Fatal(err)
		}
		if err := chromedp.Do(test,
			chromedp.SendKeys(css("#prompt"), "Запусти тесты"),
			chromedp.Click(css("#send")),
			chromedp.WaitVisible(css(".dev-allow button")),
			chromedp.Click(css(".dev-allow button")),
			poll(`document.querySelector('#work-body .chat-run:not([hidden]) .chat-run-state')?.textContent==='Готово'`)); err != nil {
			t.Fatal("local checks", err)
		}
		if os.Getenv("AGENTUM_DOCKER_TEST") == "1" {
			if e := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"test":"node --test"}}`), 0600); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(filepath.Join(dir, "docker.test.js"), []byte(`require('node:test')('isolated',()=>require('node:assert').equal(process.getuid(),10001))`), 0600); e != nil {
				t.Fatal(e)
			}
			if err := chromedp.Do(test, chromedp.SendKeys(css("#prompt"), "Запусти тесты"), chromedp.Click(css("#send")),
				chromedp.WaitVisible(css(".dev-allow select")),
				poll(`(()=>{const s=document.querySelector(".dev-allow select");s.value="docker";s.dispatchEvent(new Event('change'));return s.value==='docker'})()`),
				chromedp.Click(css(".dev-allow button")),
				poll(`(()=>{const job=[...document.querySelectorAll('.chat-run')].at(-1);return job.textContent.includes('Docker · сборка')&&job.querySelector('.chat-run-state')?.textContent==='Готово'})()`)); err != nil {
				t.Fatal("docker checks", err)
			}
		}
	}
	if runtime.GOOS == "windows" && !clientTools && !recoverReview {
		// The mock only checks the grant. It never requests a real frame or input.
		access, stop := context.WithTimeout(test, 16*time.Second)
		defer stop()
		if err := chromedp.Do(access,
			chromedp.Click(css("#prompt")), chromedp.SendKeys(css("#prompt"), "Проверка разрешения"), chromedp.Click(css("#send")),
			chromedp.WaitVisible(css(".desktop-allow")),
			chromedp.SendKeys(css("#prompt"), "Черновик"),
			chromedp.Click(css(".desktop-config")),
			chromedp.WaitVisible(css("#integration-body select")),
			chromedp.Evaluate[chromedp.Void](`const mode=document.querySelectorAll('#integration-body select')[1];mode.value='uia';mode.dispatchEvent(new Event('change'))`),
			chromedp.Click(css("#integration-body button.primary")),
			chromedp.WaitNotVisible(css("#integrations")),
			chromedp.Click(css(".desktop-allow")),
			chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
				_, e := chromedp.Run(ctx, chromedp.Poll[bool](`!document.querySelector('.desktop-allow')&&document.body.innerText.includes('Управление предоставлено тестовой роли')&&document.querySelector('#prompt').value==='Черновик'`))
				return e
			}),
			chromedp.Click(css("#prompt")), chromedp.Evaluate[chromedp.Void](`document.querySelector("#prompt").value=""`),
			chromedp.SendKeys(css("#prompt"), "Проверка отказа"), chromedp.Click(css("#send")),
			chromedp.WaitVisible(css(".desktop-deny")), chromedp.Click(css(".desktop-deny")),
			chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
				_, e := chromedp.Run(ctx, chromedp.Poll[bool](`document.body.innerText.includes('Доступ к ПК отклонён')`))
				return e
			}),
		); err != nil {
			detail, _ := chromedp.Run(test, chromedp.Evaluate[string](`document.body.innerText.slice(-650)+' / '+document.querySelector('#prompt').value`))
			t.Fatal("permission flow", err, detail)
		}
		if permissionRequests.Load() != 2 || desktopRuns.Load() != 1 {
			t.Fatal("permission replay", permissionRequests.Load(), desktopRuns.Load())
		}
	}
	for file, expected := range map[string]string{filepath.Join(dir, "index.html"): "untouched", filepath.Join(path, "dist", "index.html"): "<!doctype html><h1>Ready</h1>"} {
		if b, e := os.ReadFile(file); e != nil || string(b) != expected {
			t.Fatal(file, e)
		}
	}
}
