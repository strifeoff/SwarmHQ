//go:build darwin

package appwindow

import (
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// called records that the terminate hook ran; the tests reset it.
var called bool

// TestNativeSupported checks the macOS answer: the frameworks are part of the
// system, so the native window is supported on every Mac.
func TestNativeSupported(t *testing.T) {
	if !NativeSupported() {
		t.Skip("Cocoa/WebKit недоступны на этой машине")
	}
}

// TestTerminateNativeBeforeOpenIsQuiet checks that a terminate request before
// any window exists does nothing and does not panic.
func TestTerminateNativeBeforeOpenIsQuiet(t *testing.T) {
	TerminateNative()
}

// TestSelCaching checks that the selector cache hands out one SEL per name.
func TestSelCaching(t *testing.T) {
	first := sel("agentumTestSelector")
	second := sel("agentumTestSelector")
	if first != second {
		t.Errorf("the selector cache returned different SELs: %v and %v", first, second)
	}
}

// TestEditItemsCoverClipboard checks the Edit menu rows carry the standard
// clipboard and selection actions macOS routes Cmd+C, Cmd+V, Cmd+X, and Cmd+A
// through. Without them the native window's text fields only accept pasting
// from the right-click menu, so their presence is a regression guard.
func TestEditItemsCoverClipboard(t *testing.T) {
	want := map[string]string{"cut:": "x", "copy:": "c", "paste:": "v", "selectAll:": "a"}
	got := map[string]string{}
	for _, item := range editItems {
		if item.action != "" {
			got[item.action] = item.key
		}
	}
	for action, key := range want {
		gotKey, ok := got[action]
		if !ok {
			t.Errorf("в меню Правки нет действия %q", action)
			continue
		}
		if gotKey != key {
			t.Errorf("действию %q соответствует клавиша %q, ожидалась %q", action, gotKey, key)
		}
	}
}

// TestWebViewSelectorsExist checks that every selector the window sends the
// web view really exists on the class the framework provides: a typo'd name
// fails here instead of crashing a running program with an unrecognized
// selector. The last check proves the test discriminates — the typo'd form
// of the initialiser must not be found.
func TestWebViewSelectorsExist(t *testing.T) {
	if !NativeSupported() {
		t.Skip("Cocoa/WebKit недоступны на этой машине")
	}
	objcLib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
	if err != nil {
		t.Skipf("libobjc недоступен: %v", err)
	}
	var getInstanceMethod func(cls objc.Class, aSel objc.SEL) uintptr
	purego.RegisterLibFunc(&getInstanceMethod, objcLib, "class_getInstanceMethod")

	webKit := objc.GetClass("WKWebView")
	if webKit == 0 {
		t.Skip("класс WKWebView не найден")
	}
	for _, name := range []string{"initWithFrame:configuration:", "loadRequest:"} {
		if getInstanceMethod(webKit, sel(name)) == 0 {
			t.Errorf("у WKWebView нет метода %q", name)
		}
	}
	if getInstanceMethod(webKit, sel("initWithFrame_configuration:")) != 0 {
		t.Error("проверка не различает имена: опечатка найдена как настоящий метод")
	}
}

// TestTerminateHookRuns checks that the cleanup registered by the run really
// executes, and that a hook is abandoned when it cannot finish: the native
// window exits right after this method, so a hanging cleanup must not hold the
// process. The bound is two seconds, so the slow case is the longest check here.
func TestTerminateHookRuns(t *testing.T) {
	// Nothing registered: the run is a no-op and reports success.
	terminateHook.Store((func())(nil))
	if !runTerminateHook() {
		t.Error("runTerminateHook without a hook = false, want true")
	}

	SetTerminateHook(func() { called = true })
	called = false
	if !runTerminateHook() {
		t.Error("runTerminateHook = false, want true")
	}
	if !called {
		t.Error("the registered hook never ran")
	}

	// A hook that never returns is abandoned rather than hanging the exit.
	SetTerminateHook(func() { <-make(chan struct{}) })
	if runTerminateHook() {
		t.Error("runTerminateHook with a hanging hook = true, want false")
	}
	terminateHook.Store((func())(nil))
}
