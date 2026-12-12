package httpapi

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/product"
)

// webHandler serves the built screens. A path that names no file gets
// index.html, so that the screens' own addresses work when typed or reloaded.
// Without index.html, a plain page says the screens are not part of this
// build, in both product languages.
func webHandler(files fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || hidden(name) || !serveFile(w, r, files, name) {
			if !serveFile(w, r, files, "index.html") {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "The web screens are not part of this build of "+product.Name+".\n"+
					product.Name+" programının bu derlemesinde web ekranları yok.\n")
			}
		}
	})
}

// hidden reports a path with a part starting with a dot, which is never
// served (the placeholder .gitkeep, for one).
func hidden(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// serveFile serves one regular file and reports whether it existed.
func serveFile(w http.ResponseWriter, r *http.Request, files fs.FS, name string) bool {
	if files == nil {
		return false
	}
	// A directory, or anything that cannot be read, is not a file to serve.
	data, err := fs.ReadFile(files, name)
	if err != nil {
		return false
	}
	if name == "index.html" {
		// The page names the current build's files; it must be fetched
		// again after an update.
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	return true
}
