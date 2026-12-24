// Package webui carries the static files of the Agentum web interface. The
// front end is a plain index.html, app.js, and style.css committed under dist/,
// so neither Node nor a bundler is needed to build the project: the files are
// embedded into the binary and served from memory.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed dist
var assets embed.FS

// Assets returns the file system of the front end, rooted at the contents of
// the dist directory: "index.html", "app.js", and "style.css".
func Assets() fs.FS {
	sub, err := fs.Sub(assets, "dist")
	if err != nil {
		// The embed pattern above is a constant, so this cannot happen.
		panic(err)
	}
	return sub
}

// Files returns the names of the embedded front end files, sorted.
func Files() []string {
	entries, err := fs.Glob(Assets(), "*")
	if err != nil {
		return nil
	}
	return entries
}
