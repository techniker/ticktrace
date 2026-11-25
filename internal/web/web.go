// Package web embeds the built single-page app.
//
// Layout of the embedded dist directory:
//
//   - dist/index.html is a tiny placeholder that is committed, so that
//     `go build` and `go test ./...` work without Node.
//   - dist/app/ is the real frontend. It is git-ignored and written by the
//     Vite build in web/ (`make web`, or the Node stage of the Dockerfile).
//     Building never modifies a tracked file.
//
// Dist returns dist/app when it contains an index.html and the placeholder
// root otherwise. Go tooling never regenerates dist.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

// Dist returns the built app: the contents of dist/app if it has been built,
// else the placeholder at the dist root.
func Dist() fs.FS {
	root, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // dist is embedded at build time; cannot fail
	}
	return pick(root)
}

// pick prefers the app sub-directory of root when it holds an index.html.
func pick(root fs.FS) fs.FS {
	if _, err := fs.Stat(root, "app/index.html"); err == nil {
		if app, err := fs.Sub(root, "app"); err == nil {
			return app
		}
	}
	return root
}
