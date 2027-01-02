package main

import (
	"context"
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

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

// Opt in with an absolute Chrome path. All state and the browser profile
// are isolated under the test directory. No installed model is required.
func TestBoardBrowser(t *testing.T) {
	browser := os.Getenv("AGENTUM_TEST_BROWSER")
	if browser == "" {
		t.Skip("set AGENTUM_TEST_BROWSER for browser integration")
	}
	dir := t.TempDir()
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, dir)
	}
	finishWork := make(chan struct{})
	finishChat := make(chan struct{})
	finishThinking := make(chan struct{})
	var attempts atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var input struct {
			Effort   string `json:"reasoning_effort"`
			Messages []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			w.WriteHeader(400)
			return
		}
		reply := "привет, мир"
		sys := input.Messages[0].Content
		prompt := input.Messages[len(input.Messages)-1].Content
		switch {
		case strings.Contains(prompt, "заявка-demo") && strings.Contains(sys, "Ты оркестратор Agentum"):
			reply = `{"action":"operator","reason":"Обработка заявки"}`
		case strings.Contains(prompt, "заявка-demo") && strings.Contains(sys, "Ты Прораб"):
			reply = `{"summary":"Обработка","question":"","options":[],"tasks":[{"id":"ticket","agent":"chat-0","prompt":"заявка-demo","criteria":"отчёт","depends":[]}]}`
		case strings.Contains(prompt, "заявка-demo") && strings.Contains(sys, "Проведи приёмку"):
			reply = `{"accepted":true,"report":"Заявка проверена"}`
		case strings.Contains(prompt, "заявка-demo"):
			reply = `{"result":"отчёт","changes":[]}`
		case strings.Contains(sys, "Ты оркестратор Agentum"):
			if strings.Contains(prompt, "онлайн покер") {
				reply = `{"action":"ask_user","reason":"Уточнить платформу","scope":"new","text":"На какой платформе?","options":["Платформа Windows","В браузере"]}`
			} else if strings.Contains(prompt, "Вынеси модуль") {
				reply = `{"action":"delegate_task","reason":"Добавить этап","tasks":[{"id":"extra","agent":"chat-1","prompt":"Выделить модуль","criteria":"Собрать","depends":["demo"]}]}`
			} else {
				reply = `{"action":"reply","text":"Обсудим варианты"}`
			}
		case strings.Contains(sys, "Ты Прораб"):
			if strings.Contains(prompt, "перенос запроса") {
				if strings.Contains(prompt, "Простой прототип") {
					reply = `{"summary":"Переданный план","question":"","tasks":[{"id":"demo","agent":"chat-0","prompt":"создать прототип","depends":[],"priority":1,"criteria":"запускается"}]}`
				} else {
					reply = `{"summary":"Прототип","question":"Какой объём?","options":[],"tasks":[]}`
				}
			} else if strings.Contains(prompt, "Платформа Windows") && strings.Contains(prompt, "На какой платформе?") {
				reply = `{"summary":"План разработки","question":"","options":[],"tasks":[{"id":"build","agent":"chat-1","prompt":"создать файл","depends":[],"priority":1,"criteria":"валидный код"}]}`
			} else {
				reply = `{"summary":"Уточнение","question":"На какой платформе?","options":["Платформа Windows","В браузере"],"tasks":[]}`
			}
		case strings.Contains(sys, "независимый рецензент"):
			if !strings.Contains(prompt, "demo.go") {
				t.Error("missing peer evidence")
			}
			reply = "Проверен demo.go"
		case strings.Contains(sys, "Проведи приёмку"):
			if !strings.Contains(prompt, "Проверен demo.go") {
				t.Error("missing peer report")
			}
			reply = `{"accepted":true,"report":"Готовый результат"}`
		case strings.Contains(sys, "Выполни указанное поручение"):
			reply = `{"result":"Создан файл","changes":[{"path":"demo.go","content":"package demo"}]}`
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if prompt == "Hello" {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"Проверяю приветствие\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-finishChat:
			case <-r.Context().Done():
				return
			case <-time.After(12 * time.Second):
				return
			}
		}
		if strings.Contains(sys, "Выполни указанное поручение") && !strings.Contains(prompt, "заявка-demo") {
			if attempts.Add(1) == 1 {
				if input.Effort != "medium" {
					t.Errorf("wrong automatic effort: %q", input.Effort)
				}
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"Первая попытка\"}}]}\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-time.After(16 * time.Second):
				}
				return
			}
			if input.Effort != "none" {
				t.Errorf("worker effort %q", input.Effort)
			}
			part, _ := json.Marshal(strings.Repeat("Проверяю результат сборки проекта, сверяю список файлов. ", 4))
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":%s}}]}\n\n", part)
			w.(http.Flusher).Flush()
			select {
			case <-finishThinking:
			case <-r.Context().Done():
				return
			case <-time.After(12 * time.Second):
				return
			}
			head, tail, _ := strings.Cut(reply, "файл")
			first, _ := json.Marshal(head)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", first)
			w.(http.Flusher).Flush()
			time.Sleep(1200 * time.Millisecond)
			extra, _ := json.Marshal("новый модуль проекта, проверяю структуру. Записываю ")
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", extra)
			w.(http.Flusher).Flush()
			select {
			case <-finishWork:
			case <-r.Context().Done():
				return
			case <-time.After(14 * time.Second):
				return
			}
			reply = "файл" + tail
		}
		delta, _ := json.Marshal(reply)
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", delta)
	}))
	defer host.Close()
	if err := os.MkdirAll(filepath.Join(dir, ".agentum"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".agentum", "notify.json"), []byte(`{"enabled":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"settings.json": fmt.Sprintf(`{"model":"Strata/demo","providers":[{"name":"Strata","endpoint":%q,"models":["demo"]}]}`, host.URL+"/v1"),
		"roles.json":    `{"version":1,"roles":[{"name":"Кодер","model":"Strata/demo","main":true}]}`,
		"README.md":     "Language Go",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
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
	link := waitForLine(t, out, func(line string) bool { return strings.HasPrefix(line, "http://127.0.0.1:") })
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(browser),
		chromedp.UserDataDir(filepath.Join(dir, "browser")), remote.WebSocket)
	a, stop := chromedp.NewExecAllocator(ctx, opts...)
	defer stop()
	session, closeTab := chromedp.NewContext(a)
	defer closeTab()
	test, timeout := context.WithTimeout(session, 48*time.Second)
	defer timeout()
	var saved string
	step := func(name string, actions ...chromedp.Action[chromedp.Void]) {
		t.Helper()
		if err := chromedp.Do(test, actions...); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	css := func(selector string) chromedp.CSS { return chromedp.CSS(selector) }
	poll := func(expression string) chromedp.Action[chromedp.Void] {
		return chromedp.Poll[chromedp.Void]("(" + expression + ") ? {} : false")
	}
	step("open", chromedp.Navigate(strings.TrimSpace(link)), chromedp.WaitVisible(css("#board-open")), chromedp.Click(css("#board-open")), chromedp.WaitReady(css("#board-source option")))
	step("submit", chromedp.SendKeys(css("#board-quote"), "Language Go"), chromedp.SendKeys(css("#board-fact"), "Software in Go"), chromedp.Click(css("#board-create")), chromedp.WaitVisible(css(".board-accept")))
	step("restore", chromedp.Reload(), chromedp.WaitVisible(css("#board-open")), chromedp.Click(css("#board-open")), chromedp.WaitVisible(css(".board-accept")))
	step("approve", chromedp.Click(css(".board-accept")), chromedp.WaitVisible(css("#board-facts[aria-pressed=true]")), chromedp.WaitVisible(css("#board-list article")))
	saved, err := chromedp.Run(test, chromedp.Text(css("#board-list")))
	if err != nil || !strings.Contains(saved, "Software in Go") {
		t.Fatal("missing approved fact", err)
	}
	step("optimization defaults", chromedp.Reload(), chromedp.WaitVisible(css("#roles .role-card.main")), chromedp.Click(css("#settings-open")), chromedp.WaitVisible(css("#tab-economy")), chromedp.Click(css("#tab-economy")), chromedp.WaitVisible(css(".eco-modes [data-mode=balanced][aria-pressed=true]")))
	step("change profile", chromedp.Click(css(".eco-modes [data-mode=economy]")), poll(`document.querySelector('.eco-save')?.textContent.includes('Сохранено') && document.querySelector('#eco-Context').value==='4000'`))
	step("restore profile", chromedp.Reload(), chromedp.WaitVisible(css("#roles .role-card.main")), chromedp.Click(css("#settings-open")), chromedp.WaitVisible(css("#tab-economy")), chromedp.Click(css("#tab-economy")), chromedp.WaitVisible(css(".eco-modes [data-mode=economy][aria-pressed=true]")), chromedp.Click(css(".eco-modes [data-mode=balanced]")), poll(`document.querySelector('.eco-save')?.textContent.includes('Сохранено')`))
	step("chat", chromedp.EmulateViewport(1660, 940), chromedp.Reload(), chromedp.WaitVisible(css("#chat-workflow")),
		chromedp.WaitVisible(css("#roles .role-card.main")),
		chromedp.SendKeys(css("#prompt"), "Hello"), chromedp.Evaluate[chromedp.Void](`window.chatWorkflow.availability(false,"");document.getElementById("send").click()`),
		chromedp.Click(css("#roles .role-card.main")), poll(`document.querySelector('#drawer-thinking pre')?.textContent.includes('Проверяю приветствие')`))
	close(finishChat)
	step("remove live text", poll(`!document.querySelector('#drawer-thinking pre')`), chromedp.Click(css("#drawer-close")))
	step("streamed response", poll(`document.querySelector('.msg.answer .msg-body')?.textContent.includes('привет, мир')`))
	answer, err := chromedp.Run(test, chromedp.Text(css(".msg.answer .msg-body")))
	if err != nil || !strings.Contains(answer, "привет, мир") {
		t.Fatal("missing streamed response", err)
	}
	step("duplicate role", chromedp.Click(css("#roles .role-card.add")), chromedp.WaitVisible(css(".role-picker-item.in-chat")),
		chromedp.Click(css(".role-picker-item.in-chat")),
		poll(`[...document.querySelectorAll('#roles .role-card-title')].some(item=>item.textContent==='Кодер 2')`))
	step("developer in chat", chromedp.Reload(), chromedp.WaitVisible(css("#dev-library")), poll(`!document.querySelector(".chat-modes")&&["dev-web","dev-recall","chat-facts","chat-external"].every(id=>document.getElementById(id).checked)&&!document.getElementById("dev-screen").checked`), chromedp.SendKeys(css("#prompt"), "Так давай сделаем онлайн покер техасский холдем чтоб мы с друзьями могли норм сыграть"),
		chromedp.Click(css("#send")), chromedp.WaitVisible(css(".chat-run-reply")))
	step("options and focus", chromedp.Click(css(".chat-options button")),
		chromedp.Evaluate[chromedp.Void](`(async()=>{const t=document.querySelector('.chat-run-reply');await refresh();await refresh();if(t!==document.activeElement||t.value!=='Платформа Windows'||!t.isConnected)throw Error('draft or focus lost');return {}})()`, chromedp.EvalAwaitPromise))
	step("clarify in thread", chromedp.Click(css(".chat-run-actions button")),
		poll(`document.querySelector('.chat-run-state')?.textContent === 'План готов к согласованию'`))
	step("graph", chromedp.Click(css("#work-graph")), chromedp.WaitVisible(css(".flow-node")), poll(`!document.querySelector("#messages .flow-node")&&document.querySelector(".flow-node:last-child").offsetTop>document.querySelector(".flow-node").offsetTop`), poll(`document.querySelectorAll('.flow-node').length===2 && document.querySelectorAll('.flow-canvas path').length===1`))
	step("inspect transfer", chromedp.Click(css(".flow-node:last-child")), chromedp.WaitVisible(css(".flow-inspect")),
		poll(`document.querySelector('.flow-inspect').textContent.includes('Кодер → Кодер 2')`))
	step("wide chat", chromedp.EmulateViewport(1660, 940), poll(`Math.abs(document.querySelector('.msg.user').getBoundingClientRect().right-document.querySelector('#composer').getBoundingClientRect().right)<22`))
	step("stage progress", poll(`document.querySelector('.run-total').textContent.includes('33%')`),
		chromedp.Click(css(".chat-run-actions button")),
		poll(`document.querySelector('.flow-inspect')?.textContent.includes('Первая попытка')`))
	step("change during running attempt", chromedp.Click(css(`[data-role="Кодер 2"] ~ .effort`)),
		chromedp.Click(css(`.reasoning-menu [data-effort="low"]`)),
		poll(`document.querySelector('.flow-inspect .flow-stats')?.textContent.includes('Следующая попытка · Низкое')`),
		chromedp.Click(css(".chat-run-actions button")),
		poll(`document.querySelector('.chat-run-state')?.textContent==='Пауза'`))
	step("disable reasoning on a paused job", chromedp.Click(css(`[data-role="Кодер 2"] ~ .effort`)),
		chromedp.Click(css(`.reasoning-menu [data-effort="none"]`)),
		poll(`document.querySelector('.flow-inspect .flow-stats')?.textContent.includes('После продолжения · Без рассуждений')`),
		chromedp.Click(css(".chat-run-actions button")),
		poll(`document.querySelector('.flow-inspect .flow-stats')?.textContent.includes('Режим попытки · Без рассуждений')`),
		poll(`document.querySelector('.flow-node[data-state=running] progress')?.value===2 && document.querySelector('[data-role="Кодер 2"] .role-stage')?.textContent.includes('создать файл')`),
		chromedp.Click(css(".flow-inspect button")),
		poll(`document.querySelector('#drawer-workflow .thinking-stream pre')?.textContent.includes('результат сборки') && document.querySelector('.flow-inspect .thinking-warning')?.textContent.includes('цикл') && document.querySelector('#drawer-workflow .thinking-warning')?.textContent.includes('отключённом')`))
	close(finishThinking)
	step("text after reasoning",
		poll(`document.querySelector('#drawer-workflow .flow-preview')?.textContent.includes('Создан') && document.querySelector('#drawer-counters').textContent.includes('Генерация')`))
	step("active progress remains visible", poll(`document.querySelector('.dock-job')?.textContent.includes('Кодер 2')`),
		poll(`document.querySelector('#drawer-workflow .flow-preview')?.textContent.includes('новый модуль') && /[1-9].*ток\/с/.test(document.querySelector('[data-role="Кодер 2"] .role-counters').textContent) && document.querySelector('.supervisor-next').textContent.includes('Контроль')`),
		chromedp.Click(css(".dock-job")), chromedp.Sleep(350*time.Millisecond))
	if path := os.Getenv("AGENTUM_TEST_CAPTURE"); path != "" {
		image, e := chromedp.Run(test, chromedp.FullScreenshot(100))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(path, image, 0600); e != nil {
			t.Fatal(e)
		}
	}
	step("navigate from worker", chromedp.Click(css("#drawer-workflow button")), poll(`document.querySelector('.flow-node[aria-pressed=true]')?.dataset.task==='build'`))
	close(finishWork)
	step("approve plan",
		poll(`document.querySelector('.chat-run-state')?.textContent === 'Результат готов к приёмке'`))
	step("finished progress", poll(`document.querySelector('.run-total').textContent.includes('100%')&&document.querySelectorAll('.flow-node[data-state=done]').length===4`))
	step("hybrid board", poll(`document.querySelector('.team-owner').textContent.includes('demo.go')&&document.querySelector('.team-feed').textContent.includes('Проверен demo.go')`))
	step("token details", poll(`document.querySelector('.eco-usage table')?.textContent.includes("Приёмка")&&document.querySelector('.eco-files')?.textContent.includes("demo.go")`))
	step("volatile reasoning", poll(`!document.body.textContent.includes('результат сборки')&&!JSON.stringify(localStorage).includes('результат сборки')&&!JSON.stringify(localStorage).includes('Проверяю приветствие')`))
	step("save draft without approval", chromedp.Click(css("#work-task")), chromedp.Click(css(".run-file-controls button")),
		poll(`document.querySelector('.run-file-status.saved')?.textContent.includes('Agentum-draft-') && document.querySelector('.chat-run-state')?.textContent==='Результат готов к приёмке'`))
	copies, err := filepath.Glob(filepath.Join(dir, "Agentum-draft-*", "demo.go"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("missing draft %v %v", copies, err)
	}
	if body, err := os.ReadFile(copies[0]); err != nil || string(body) != "package demo" {
		t.Fatalf("invalid draft %v", err)
	}
	step("accept", chromedp.Click(css(".chat-run-actions button")),
		poll(`document.querySelector('.chat-run-state')?.textContent === 'Готово'`))
	step("restore run", chromedp.Reload(), chromedp.WaitVisible(css(".work-link")), chromedp.Click(css(".work-link")),
		poll(`document.querySelector('.chat-run-state')?.textContent === 'Готово'`))
	step("restore history and graph", poll(`document.querySelector('.chat-run-reply-sent')?.textContent.includes('Платформа Windows')&&document.querySelectorAll('.flow-node').length===4&&document.querySelector('.team-feed')?.textContent.includes('Проверен demo.go')`))
	step("single to team", chromedp.SendKeys(css("#prompt"), "Обсудим перенос запроса"), chromedp.Click(css("#send")),
		chromedp.WaitVisible(css(".dev-handoff button")), chromedp.Click(css(".dev-handoff button")),
		poll(`document.querySelector('#dev-route').value==='new'&&document.querySelector('#prompt').value==='Обсудим перенос запроса'&&!document.querySelector('.dev-single .flow-node')`))
	step("choices without model options", chromedp.Click(css("#send")), chromedp.WaitVisible(css(".chat-run-reply")),
		poll(`document.querySelectorAll('.chat-options button').length===2&&document.querySelector('#dev-route').value==='auto'`))
	step("typed clarification keeps graph", chromedp.SendKeys(css("#prompt"), "Простой прототип"), chromedp.Click(css("#send")),
		poll(`document.querySelector('#work-body .chat-run:not([hidden]) .chat-run-state')?.textContent==='План готов к согласованию'&&[...document.querySelectorAll('.flow-node')].at(-1)?.textContent.includes('Кодер 2')&&document.querySelectorAll('.dev-single').length===1`))
	step("extend existing graph", chromedp.SendKeys(css("#prompt"), "Вынеси модуль"), chromedp.Click(css("#send")), chromedp.WaitVisible(css("#confirm-yes")), chromedp.Click(css("#confirm-yes")),
		poll(`document.querySelector('.flow-node[data-task=extra]')?.textContent.includes('Кодер 2')`))
	step("MCP role", chromedp.WaitNotVisible(css("#confirm-yes")), chromedp.Click(css("#roles .role-card.add")))
	step("MCP choose", chromedp.WaitVisible(css("#role-mcp")), chromedp.Click(css("#role-mcp")))
	step("MCP setup", chromedp.WaitVisible(css("#integration-body textarea")), chromedp.Click(css("#integration-close")))
	step("operator link", chromedp.Click(css("#work-settings summary")), chromedp.Click(css("#operator-link")),
		chromedp.WaitVisible(css("#integration-body .primary")), chromedp.Click(css("#integration-body .primary")),
		chromedp.WaitVisible(css("#integration-body textarea[readonly]")), chromedp.Click(css("#integration-close")))
	step("automatic operator", chromedp.WaitNotVisible(css("#integrations")), chromedp.SendKeys(css("#prompt"), "заявка-demo"), chromedp.Click(css("#send")), poll(`document.querySelector("#messages").textContent.includes("Оператор")&&document.querySelector("#messages").textContent.includes("Заявка проверена")&&document.querySelector("#work-body").textContent.includes("приоритет 50")`))
	step("auto save provider", chromedp.Click(css("#settings-open")), chromedp.WaitVisible(css(".provider-row")),
		chromedp.Evaluate[chromedp.Void](`(()=>{settingsDoc.providers[0].pricing.inputPer1M=4;settingsAutosave('form');return {}})()`),
		poll(`document.querySelector('#settings-modal-status')?.textContent.toLowerCase().includes('сохранен')`))
	content, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil || !strings.Contains(string(content), `"inputPer1M": 4`) {
		t.Fatal("provider autosave missing from disk", err)
	}
}
