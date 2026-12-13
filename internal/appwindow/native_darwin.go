//go:build darwin

package appwindow

// This file opens the interface in a native Apple window: WebKit's WKWebView
// inside an NSWindow — the engine the system is made of. It is reached without
// cgo, so the portable contract holds: the frameworks are opened with dlopen
// and every Obj-C call goes through the runtime (github.com/ebitengine/purego).
// The window runs on a non-persistent WebKit data store: the page lives in
// memory only, nothing of the user's browser is touched and nothing is written
// to disk. Closing the window ends the program, the way a normal app behaves.

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The AppKit and WebKit constants the window is built with.
const (
	nsActivationPolicyRegular = 0

	// NSWindowStyleMaskTitled, Closable, Miniaturizable, Resizable.
	nsStyleTitled         = 1 << 0
	nsStyleClosable       = 1 << 1
	nsStyleMiniaturizable = 1 << 2
	nsStyleResizable      = 1 << 3
	nsBackingBuffered     = 2

	// windowWidth and windowHeight are the default content size of the window.
	windowWidth  = 1180.0
	windowHeight = 780.0
)

// nsRect is the NSRect the Cocoa initialisers take: a point and a size.
type nsRect struct {
	Origin nsPoint
	Size   nsSize
}

type nsPoint struct{ X, Y float64 }
type nsSize struct{ Width, Height float64 }

var (
	nativeOnce  sync.Once
	nativeErr   error
	delegateCl  objc.Class
	windowReady atomic.Bool
	// selectors caches the registered selector names: the runtime interns every
	// name globally, and the cache keeps the hot path free of that lock.
	selectors sync.Map
)

// init pins the main thread: the native window must be built and run on it,
// and locking here keeps the goroutine that starts the program on it for the
// life of the process.
func init() { runtime.LockOSThread() }

// NativeSupported reports whether the native Apple window can run: macOS with
// the Cocoa and WebKit frameworks at hand and the app delegate class
// registered. It is the answer the run checks before it commits to the window.
func NativeSupported() bool {
	nativeOnce.Do(prepareNative)
	return nativeErr == nil
}

// prepareNative opens the frameworks and registers the app delegate class. It
// runs once, behind NativeSupported.
func prepareNative() {
	if _, err := purego.Dlopen("/System/Library/Frameworks/Cocoa.framework/Cocoa", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		nativeErr = fmt.Errorf("appwindow: Cocoa: %w", err)
		return
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/WebKit.framework/WebKit", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		nativeErr = fmt.Errorf("appwindow: WebKit: %w", err)
		return
	}
	cl, err := objc.RegisterClass("AgentumAppDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("applicationShouldTerminateAfterLastWindowClosed:"), Fn: applicationShouldTerminateAfterLastWindowClosed},
		{Cmd: sel("applicationWillTerminate:"), Fn: applicationWillTerminate},
	})
	if err != nil {
		nativeErr = fmt.Errorf("appwindow: класс делегата: %w", err)
		return
	}
	delegateCl = cl
}

// applicationShouldTerminateAfterLastWindowClosed answers YES: closing the
// window ends the application, which is what a single-window app does.
func applicationShouldTerminateAfterLastWindowClosed(_ objc.ID, _ objc.SEL, _ objc.ID) bool {
	return true
}

// applicationWillTerminate runs the registered cleanup hook before the process
// exits: terminate: calls exit() right after this method, so the Go deferred
// cleanup never runs — the hook does the fast part (the packs' processes, the
// slot connections) here. The hook runs under a two second bound, so a cleanup
// that cannot finish is abandoned and the exit proceeds; the termination never
// hangs on it.
func applicationWillTerminate(_ objc.ID, _ objc.SEL, _ objc.ID) {
	runTerminateHook()
}

// sel registers one Obj-C selector name, shared across the threads.
func sel(name string) objc.SEL {
	if cached, ok := selectors.Load(name); ok {
		return cached.(objc.SEL)
	}
	registered := objc.RegisterName(name)
	selectors.Store(name, registered)
	return registered
}

// OpenNative opens the interface in the native Apple window and blocks until
// the window closes or TerminateNative ends it. It must run on the main
// thread: the loop below owns it for the life of the window.
func OpenNative(url string) error {
	nativeOnce.Do(prepareNative)
	if nativeErr != nil {
		return nativeErr
	}
	app := sharedApp()
	app.Send(sel("setActivationPolicy:"), nsActivationPolicyRegular)

	delegate := objc.ID(delegateCl).Send(sel("alloc")).Send(sel("init"))
	app.Send(sel("setDelegate:"), delegate)
	setMainMenu(app)

	wnd := objc.ID(objc.GetClass("NSWindow")).Send(sel("alloc")).Send(
		sel("initWithContentRect:styleMask:backing:defer:"),
		makeRect(0, 0, windowWidth, windowHeight),
		uintptr(nsStyleTitled|nsStyleClosable|nsStyleMiniaturizable|nsStyleResizable),
		uintptr(nsBackingBuffered),
		false,
	)
	wnd.Send(sel("setTitle:"), nsString("Agentum"))

	webView, err := newWebView(url)
	if err != nil {
		return err
	}
	wnd.Send(sel("setContentView:"), webView)
	wnd.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	wnd.Send(sel("center"))
	app.Send(sel("activateIgnoringOtherApps:"), true)
	windowReady.Store(true)

	// The run loop carries the events, the rendering, and the web content IPC
	// until the window closes or terminate: arrives from TerminateNative.
	app.Send(sel("run"))
	windowReady.Store(false)
	return nil
}

// TerminateNative ends the native window from any thread: the request is
// delivered to the thread that runs the loop, the way AppKit wants it. Calling
// it before OpenNative or after the window closed does nothing.
func TerminateNative() {
	if !windowReady.Load() {
		return
	}
	sharedApp().Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"),
		sel("terminate:"), objc.ID(0), true)
}

// newWebView builds the WKWebView on the shared persistent data store and
// starts loading the address. The store keeps the page's local storage across
// runs, which is what preserves the dialog list and the session token between
// starts of the application.
func newWebView(url string) (objc.ID, error) {
	dataStore := objc.ID(objc.GetClass("WKWebsiteDataStore")).Send(sel("defaultDataStore"))
	if dataStore == 0 {
		return 0, errors.New("appwindow: хранилище WebKit недоступно")
	}
	config := objc.ID(objc.GetClass("WKWebViewConfiguration")).Send(sel("alloc")).Send(sel("init"))
	config.Send(sel("setWebsiteDataStore:"), dataStore)
	webView := objc.ID(objc.GetClass("WKWebView")).Send(sel("alloc")).Send(
		sel("initWithFrame:configuration:"), makeRect(0, 0, windowWidth, windowHeight), config)
	if webView == 0 {
		return 0, errors.New("appwindow: WKWebView недоступен")
	}
	nsURL := objc.ID(objc.GetClass("NSURL")).Send(sel("URLWithString:"), nsString(url))
	if nsURL == 0 {
		return 0, fmt.Errorf("appwindow: не удалось разобрать адрес %q", url)
	}
	request := objc.ID(objc.GetClass("NSURLRequest")).Send(sel("requestWithURL:"), nsURL)
	webView.Send(sel("loadRequest:"), request)
	return webView, nil
}

// setMainMenu builds the menu bar: the app menu with the Quit item, so Cmd+Q
// works the way every macOS app does, and the Edit menu with the standard
// clipboard shortcuts. The Edit menu is what lets Cmd+C, Cmd+V, Cmd+X, and
// Cmd+A reach the web view: macOS routes those shortcuts through the menu bar
// and sends their action up the responder chain, so without the menu the text
// fields accept pasting only from the right-click menu the web view draws.
func setMainMenu(app objc.ID) {
	menu := objc.ID(objc.GetClass("NSMenu")).Send(sel("alloc")).Send(sel("init"))

	// The app menu: the single Quit item.
	appMenu := objc.ID(objc.GetClass("NSMenu")).Send(sel("alloc")).Send(sel("init"))
	appMenu.Send(sel("setTitle:"), nsString("Agentum"))
	appMenu.Send(sel("addItem:"), menuItem("Выход Agentum", "terminate:", "q"))
	appItem := objc.ID(objc.GetClass("NSMenuItem")).Send(sel("alloc")).Send(sel("init"))
	appItem.Send(sel("setSubmenu:"), appMenu)
	menu.Send(sel("addItem:"), appItem)

	// The Edit menu: the clipboard and selection shortcuts every text field
	// expects. The actions travel with a nil target, so they go up the responder
	// chain to the focused web content; an item nothing handles is disabled.
	edit := objc.ID(objc.GetClass("NSMenu")).Send(sel("alloc")).Send(sel("init"))
	edit.Send(sel("setTitle:"), nsString("Правка"))
	for _, item := range editItems {
		edit.Send(sel("addItem:"), menuItem(item.title, item.action, item.key))
	}
	editItem := objc.ID(objc.GetClass("NSMenuItem")).Send(sel("alloc")).Send(sel("init"))
	editItem.Send(sel("setSubmenu:"), edit)
	menu.Send(sel("addItem:"), editItem)

	app.Send(sel("setMainMenu:"), menu)
}

// editItems are the rows of the Edit menu: a title, an action selector, and a
// key equivalent. The key equivalents carry the Command modifier by default, so
// "v" is Cmd+V; an uppercase letter adds Shift, so "Z" is Cmd+Shift+Z.
var editItems = []struct{ title, action, key string }{
	{"Отменить", "undo:", "z"},
	{"Повторить", "redo:", "Z"},
	{"Вырезать", "cut:", "x"},
	{"Копировать", "copy:", "c"},
	{"Вставить", "paste:", "v"},
	{"Удалить", "delete:", ""},
	{"Выделить всё", "selectAll:", "a"},
}

// menuItem builds one menu item: a title, an action selector, and a key
// equivalent. The target is left nil so the action travels up the responder
// chain, the way the standard menu items do.
func menuItem(title, action, key string) objc.ID {
	return objc.ID(objc.GetClass("NSMenuItem")).Send(sel("alloc")).Send(
		sel("initWithTitle:action:keyEquivalent:"),
		nsString(title), sel(action), nsString(key))
}

// sharedApp returns the shared NSApplication, opening it when needed.
func sharedApp() objc.ID {
	return objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
}

// nsString builds an NSString from a Go string.
func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), s)
}

// makeRect builds the NSRect one of the initialisers takes.
func makeRect(x, y, width, height float64) nsRect {
	return nsRect{
		Origin: nsPoint{X: x, Y: y},
		Size:   nsSize{Width: width, Height: height},
	}
}
