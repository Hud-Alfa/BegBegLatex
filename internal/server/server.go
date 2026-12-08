// Package server is the HTTP API, the SSE event stream and the embedded UI.
package server

import (
	"crypto/subtle"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/comments"
	"github.com/begbeglatex/begbeglatex/internal/compile"
	"github.com/begbeglatex/begbeglatex/internal/engine"
	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/git"
	"github.com/begbeglatex/begbeglatex/internal/history"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

// TokenHeader carries the session token for clients that do not use the cookie.
const TokenHeader = "X-BegBeg-Token"

// ClientHeader names the SSE client (the ID of its hello event) a watch belongs to.
const ClientHeader = "X-BegBeg-Client"

// Body limits.
const (
	maxJSON     = 1 << 20
	maxComments = 8 << 20
	maxFilePut  = 50 << 20
	maxUpload   = 2 << 30
)

const heartbeatEvery = 15 * time.Second

// Deps are the collaborators of the server. Every field except OnQuit and OnClients is required.
type Deps struct {
	Version   string
	Token     string
	Port      int
	Projects  project.Store
	Scheduler compile.Scheduler
	Engine    engine.Manager
	History   history.Store
	Comments  comments.Store
	Git       git.Client
	Prefs     *Prefs
	Bus       *events.Bus
	UI        fs.FS
	Log       *slog.Logger
	// TempDir holds uploaded zips while they are imported; "" means the OS temp dir.
	TempDir string
	// OnQuit is called once after POST /api/quit has been answered.
	OnQuit func()
	// OnClients is called with the number of connected SSE clients whenever it changes.
	OnClients func(n int)
}

// Server serves the API and the UI. Create it with New.
type Server struct {
	d          Deps
	hosts      map[string]bool
	origins    map[string]bool
	cookieName string
	mux        *http.ServeMux
	static     http.Handler

	done     chan struct{}
	doneOnce sync.Once
	quitOnce sync.Once

	mu      sync.Mutex
	clients int
	// watched counts watches by owner (an SSE client ID, or "" for requests that name none)
	// and project.
	watched  map[string]map[string]int
	streams  map[string]int         // open SSE streams per client ID
	releases map[string]*time.Timer // pending releases of disconnected owners
	// watchGrace is how long a disconnected client keeps its watches, so an EventSource
	// reconnect or a page reload does not drop them.
	watchGrace time.Duration
}

// New builds the server. The Host and Origin allowlists are derived from d.Port.
func New(d Deps) *Server {
	port := strconv.Itoa(d.Port)
	s := &Server{
		d:     d,
		hosts: map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true},
		origins: map[string]bool{
			"http://127.0.0.1:" + port: true,
			"http://localhost:" + port: true,
		},
		// Cookies are not isolated by port, so a fixed name would let two instances clobber each other.
		cookieName: "begbeg_t_" + port,
		done:       make(chan struct{}),
		watched:    map[string]map[string]int{},
		streams:    map[string]int{},
		releases:   map[string]*time.Timer{},
		watchGrace: 10 * time.Second,
	}
	if s.d.Log == nil {
		s.d.Log = slog.New(slog.DiscardHandler)
	}
	s.mux = s.routes()
	s.static = http.FileServerFS(d.UI)
	return s
}

// Handler returns the root handler with all security checks applied.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// CloseStreams ends every open SSE stream; register it with http.Server.RegisterOnShutdown
// so Shutdown does not wait for them forever.
func (s *Server) CloseStreams() { s.doneOnce.Do(func() { close(s.done) }) }

// Clients reports the number of connected SSE clients.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clients
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")

	if !s.hosts[r.Host] {
		writeErr(w, errForbidden("unexpected Host header"))
		return
	}
	isAPI := len(r.URL.Path) >= 5 && r.URL.Path[:5] == "/api/"
	if !isAPI {
		s.serveUI(w, r)
		return
	}

	h.Set("Cache-Control", "no-store")
	// User files are served from /api too; a sandbox keeps any active content inert if opened directly.
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
	if err := s.checkOrigin(r); err != nil {
		writeErr(w, err)
		return
	}
	if !s.authorized(r) {
		writeErr(w, &apiError{http.StatusUnauthorized, "unauthorized", "missing or invalid session token"})
		return
	}
	s.mux.ServeHTTP(w, r)
}

// checkOrigin blocks cross-origin writes (CSRF) and any API request a browser labels as coming
// from elsewhere. "same-site" is refused as well: to a browser, a page on another 127.0.0.1 port
// is same-site.
func (s *Server) checkOrigin(r *http.Request) error {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return errForbidden("cross-site request refused")
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	if o := r.Header.Get("Origin"); o != "" && !s.origins[o] {
		return errForbidden("cross-origin request refused")
	}
	return nil
}

func (s *Server) authorized(r *http.Request) bool {
	tok := r.Header.Get(TokenHeader)
	if tok == "" {
		if c, err := r.Cookie(s.cookieName); err == nil {
			tok = c.Value
		}
	}
	return tok != "" && s.tokenOK(tok)
}

func (s *Server) tokenOK(tok string) bool {
	return subtle.ConstantTimeCompare([]byte(tok), []byte(s.d.Token)) == 1
}

func (s *Server) routes() *http.ServeMux {
	m := http.NewServeMux()
	handle := func(pattern string, fn handlerFunc) { m.Handle(pattern, s.wrap(fn)) }

	handle("GET /api/info", s.info)
	handle("GET /api/prefs", s.getPrefs)
	handle("PUT /api/prefs", s.putPrefs)
	handle("POST /api/quit", s.quit)
	m.HandleFunc("GET /api/events", s.events)

	handle("GET /api/projects", s.listProjects)
	handle("POST /api/projects", s.createProject)
	handle("POST /api/projects/open-folder", s.openFolder)
	handle("POST /api/projects/import", s.importProject)
	handle("DELETE /api/projects/{id}", s.removeProject)
	handle("POST /api/projects/{id}/rename", s.renameProject)
	handle("POST /api/projects/{id}/duplicate", s.duplicateProject)
	handle("GET /api/projects/{id}/export", s.exportProject)
	handle("GET /api/projects/{id}/settings", s.getSettings)
	handle("PUT /api/projects/{id}/settings", s.putSettings)
	handle("POST /api/projects/{id}/watch", s.watch)
	handle("POST /api/projects/{id}/unwatch", s.unwatch)

	handle("GET /api/projects/{id}/tree", s.tree)
	handle("GET /api/projects/{id}/file", s.readFile)
	handle("PUT /api/projects/{id}/file", s.writeFile)
	handle("POST /api/projects/{id}/file/mkdir", s.mkdir)
	handle("POST /api/projects/{id}/file/rename", s.moveFile)
	handle("POST /api/projects/{id}/file/delete", s.deleteFile)
	handle("POST /api/projects/{id}/upload", s.upload)

	handle("POST /api/projects/{id}/compile", s.compile)
	handle("POST /api/projects/{id}/compile/stop", s.stopCompile)
	handle("GET /api/projects/{id}/pdf", s.pdf)
	handle("GET /api/projects/{id}/log", s.log)
	handle("GET /api/projects/{id}/synctex/forward", s.synctexForward)
	handle("GET /api/projects/{id}/synctex/inverse", s.synctexInverse)

	handle("GET /api/projects/{id}/history", s.listHistory)
	handle("POST /api/projects/{id}/history", s.createSnapshot)
	handle("GET /api/projects/{id}/history/{snap}", s.snapshotFiles)
	handle("POST /api/projects/{id}/history/{snap}/restore", s.restoreSnapshot)

	handle("GET /api/projects/{id}/comments", s.listComments)
	handle("PUT /api/projects/{id}/comments", s.saveComments)

	handle("GET /api/projects/{id}/git/status", s.gitStatus)
	handle("GET /api/projects/{id}/git/log", s.gitLog)
	handle("POST /api/projects/{id}/git/init", s.gitInit)
	handle("POST /api/projects/{id}/git/commit", s.gitCommit)
	handle("POST /api/projects/{id}/git/remote", s.gitRemote)
	handle("POST /api/projects/{id}/git/push", s.gitPush)
	handle("POST /api/projects/{id}/git/pull", s.gitPull)

	m.Handle("/api/", s.wrap(func(http.ResponseWriter, *http.Request) error {
		return errNotFound("no such endpoint")
	}))
	return m
}
