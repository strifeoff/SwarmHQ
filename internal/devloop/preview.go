package devloop

import (
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func browserStep(dir string) string {
	return "Запуск в браузере · " + dir + "/index.html"
}

// WebDir also recognizes verified runs saved before interactive previews existed.
func (r Result) WebDir() string {
	if !r.Passed || r.Blocked || len(r.Steps) == 0 {
		return ""
	}
	step := r.Steps[len(r.Steps)-1]
	if step.Status == "passed" && step.Code == 0 {
		for _, dir := range []string{"dist", "build", "out", "."} {
			if step.Name == browserStep(dir) {
				return dir
			}
		}
	}
	return ""
}

type Preview struct {
	URL    string
	root   *os.Root
	server *http.Server
}

func (p *Preview) Close() {
	_ = p.server.Close()
	_ = p.root.Close()
}

// Run the user's page on a separate origin, without the desktop API or its token.
// Only regular files under the selected output directory can be served.
func StartPreview(project *os.Root, dir string) (*Preview, error) {
	if dir != "." {
		fi, err := project.Lstat(dir)
		if err != nil || !fi.IsDir() {
			return nil, os.ErrNotExist
		}
	}
	root, err := project.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if fi, e := root.Lstat("index.html"); e != nil || !fi.Mode().IsRegular() {
		root.Close()
		return nil, os.ErrNotExist
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		root.Close()
		return nil, err
	}
	host := listener.Addr().String()
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Host != host || (req.Method != http.MethodGet && req.Method != http.MethodHead) {
			http.NotFound(w, req)
			return
		}
		path := strings.TrimPrefix(req.URL.Path, "/")
		if path == "" || strings.HasSuffix(path, "/") {
			path += "index.html"
		}
		if !fs.ValidPath(path) || strings.ContainsAny(path, "\\:") || strings.Contains("/"+path, "/.") || !filepath.IsLocal(filepath.FromSlash(path)) {
			http.NotFound(w, req)
			return
		}
		f, err := root.Open(filepath.FromSlash(path))
		if err != nil {
			http.NotFound(w, req)
			return
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs") {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		http.ServeContent(w, req, path, fi.ModTime(), f)
	})
	go srv.Serve(listener)
	return &Preview{URL: "http://" + host + "/", root: root, server: srv}, nil
}
