package devloop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

func browserPath() string {
	if p := os.Getenv("AGENTUM_TEST_BROWSER"); p != "" {
		return p
	}
	for _, base := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if dir := os.Getenv(base); dir != "" {
			for _, rel := range []string{"Google/Chrome/Application/chrome.exe", "Microsoft/Edge/Application/msedge.exe"} {
				p := filepath.Join(dir, rel)
				if _, err := os.Stat(p); err == nil {
					return p
				}
			}
		}
	}
	return ""
}

// Serve the built assets only while checking the page, on a private port.
// Verify visible content and uncaught errors, in addition to the HTTP status.
func (r *runner) browser(dir string) bool {
	name := browserStep(dir)
	r.notify(Step{Name: name, Status: "running"})
	start := time.Now()
	project, err := os.OpenRoot(r.dir)
	if err != nil {
		return r.fail(name, "Папка проекта недоступна", true)
	}
	defer project.Close()
	preview, err := StartPreview(project, dir)
	if err != nil {
		return r.fail(name, err.Error(), true)
	}
	defer preview.Close()
	address := preview.URL
	ctx, stop := context.WithTimeout(r.ctx, 45*time.Second)
	defer stop()
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	if path := browserPath(); path != "" {
		opts = append(opts, chromedp.ExecPath(path))
	}
	alloc, closeAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer closeAlloc()
	tab, closeTab := chromedp.NewContext(alloc)
	defer closeTab()
	_, err = chromedp.Run(tab, func(ctx context.Context, t *chromedp.Target) (page.AddScriptToEvaluateOnNewDocumentResult, error) {
		return cdp.Call(ctx, t, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `
   window.__agentumErrors=[];
   addEventListener("error",e=>{if(e.message || e.target?.tagName==="SCRIPT")window.__agentumErrors.push(e.message||"Не загружен скрипт "+e.target.src)},true);
   addEventListener("unhandledrejection",e=>window.__agentumErrors.push(String(e.reason)));
  `})
	})
	if err != nil {
		return r.fail(name, "Не удалось открыть Chromium или Edge. "+err.Error(), true)
	}
	if err = chromedp.Do(tab, chromedp.Navigate(address), chromedp.Sleep(1400*time.Millisecond)); err != nil {
		return r.fail(name, err.Error(), false)
	}
	detail, err := chromedp.Run(tab, chromedp.Evaluate[string](`(()=>{
 const errors=window.__agentumErrors||[];
 if(errors.length)return errors.slice(0,4).join("\n").slice(0,2000);
 if(!document.body?.innerText.trim() && ![...document.querySelectorAll("canvas,svg,img,video")].some(e=>e.clientHeight&&e.clientWidth))return "После запуска страница пуста";
 if(document.querySelector("vite-error-overlay"))return "Ошибка Vite при запуске";
 return "";
 })()`))
	if err != nil {
		return r.fail(name, err.Error(), false)
	}
	if detail != "" {
		return r.fail(name, strings.ReplaceAll(detail, address, "/"), false)
	}
	return r.finish(Step{Name: name, Status: "passed", DurationMS: time.Since(start).Milliseconds(), Output: fmt.Sprintf("Открыт %s/index.html. Есть содержимое, при загрузке ошибок JavaScript не обнаружено.", dir)})
}
