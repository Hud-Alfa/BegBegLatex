package server

import (
	"errors"
	"io/fs"
	"net/http"
)

const uiCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self' blob:; " +
	"img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; " +
	"connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'"

const notBuiltPage = `<!doctype html><meta charset="utf-8"><title>BegBegLatex</title>
<p>UI not built — run <code>npm run build</code> and rebuild the binary.</p>
`

// serveUI serves the embedded UI without authentication; the UI itself holds no secrets.
func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", uiCSP)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		writeErr(w, &apiError{http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"})
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/index.html" {
		if _, err := fs.Stat(s.d.UI, "index.html"); errors.Is(err, fs.ErrNotExist) {
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			w.Write([]byte(notBuiltPage))
			return
		}
	}
	// The assets are embedded in the binary; revalidating keeps an upgraded app from
	// running a stale bundle.
	h.Set("Cache-Control", "no-cache")
	s.static.ServeHTTP(w, r)
}
