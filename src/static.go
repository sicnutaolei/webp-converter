package main

import (
	"bytes"
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

func runtimeNumCPU() int { return runtime.NumCPU() }

func execLookPath(name string) (string, error) { return exec.LookPath(name) }

func (a *App) staticHandler() http.Handler {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean(r.URL.Path)
		if p == "/" || p == "." || p == "" {
			p = "/index.html"
		}
		if strings.Contains(p, "..") || strings.HasPrefix(path.Base(p), ".") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(p, "/")
		data, err := fs.ReadFile(sub, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ctype := mime.TypeByExtension(path.Ext(name))
		if ctype == "" {
			ctype = http.DetectContentType(data)
		}
		if strings.HasSuffix(name, ".html") {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		w.Header().Set("Content-Type", ctype)
		http.ServeContent(w, r, name, buildTime, bytes.NewReader(data))
	})
}

var buildTime = time.Now()
