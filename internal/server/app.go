package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/prefs"
)

// Prefs holds the current preferences in memory and persists changes. The scheduler reads
// them through Get on every compile, so it must stay cheap.
type Prefs struct {
	mu   sync.RWMutex
	path string
	cur  prefs.Prefs
}

// LoadPrefs reads prefs from path. On error the holder still works with defaults and the
// error is returned for logging.
func LoadPrefs(path string) (*Prefs, error) {
	p, err := prefs.Load(path)
	return &Prefs{path: path, cur: p}, err
}

func (p *Prefs) Get() prefs.Prefs {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cur
}

// Put validates and saves next, then makes it current.
func (p *Prefs) Put(next prefs.Prefs) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := prefs.Save(p.path, next); err != nil {
		return err
	}
	p.cur = next
	return nil
}

func (s *Server) info(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": s.d.Version,
		"os":      runtime.GOOS,
		"arch":    runtime.GOARCH,
		"engines": s.d.Engine.Info(r.Context()),
		"git":     s.d.Git.Available(),
	})
	return nil
}

func (s *Server) getPrefs(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, http.StatusOK, s.d.Prefs.Get())
	return nil
}

// putPrefs merges the body into the current prefs, so the UI may send only what changed.
// Unknown keys are ignored rather than refused, to keep older and newer UIs working.
func (s *Server) putPrefs(w http.ResponseWriter, r *http.Request) error {
	next := s.d.Prefs.Get()
	if err := decodeJSON(w, r, &next, maxJSON); err != nil {
		return err
	}
	if err := s.d.Prefs.Put(next); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, next)
	return nil
}

func (s *Server) quit(w http.ResponseWriter, r *http.Request) error {
	w.WriteHeader(http.StatusNoContent)
	if s.d.OnQuit != nil {
		// Run after the handler returns so the client gets its answer before shutdown starts.
		s.quitOnce.Do(func() { go s.d.OnQuit() })
	}
	return nil
}

// addClient adjusts the SSE client count; an increment fails once maxSSEClients are open.
func (s *Server) addClient(delta int) bool {
	s.mu.Lock()
	if delta > 0 && s.clients+delta > maxSSEClients {
		s.mu.Unlock()
		return false
	}
	s.clients += delta
	n := s.clients
	s.mu.Unlock()
	if s.d.OnClients != nil {
		s.d.OnClients(n)
	}
	return true
}

// events streams bus events as unnamed SSE messages, so EventSource.onmessage sees all of them.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	if !s.addClient(1) {
		writeErr(w, &apiError{http.StatusServiceUnavailable, "too_many_streams", "too many open event streams"})
		return
	}
	defer s.addClient(-1)
	rc := http.NewResponseController(w)
	// The stream is long-lived; a server-wide write deadline must not cut it.
	_ = rc.SetWriteDeadline(time.Time{})

	ch := s.d.Bus.Subscribe()
	defer s.d.Bus.Unsubscribe(ch)
	cid := s.connectClient(r.Header.Get("Last-Event-ID"))
	defer s.disconnectClient(cid)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	// A named event whose id a reconnecting client may send back as Last-Event-ID. The UI's
	// fetch reader ignores event names, hence the type field.
	if _, err := fmt.Fprintf(w, "retry: 2000\nid: %s\nevent: hello\ndata: {\"type\":\"hello\",\"clientId\":%q}\n\n", cid, cid); err != nil {
		return
	}
	if rc.Flush() != nil {
		return
	}

	tick := time.NewTicker(heartbeatEvery)
	defer tick.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case <-tick.C:
			_, err = fmt.Fprint(w, ": ping\n\n")
		case e, ok := <-ch:
			if !ok {
				return
			}
			data, merr := json.Marshal(e)
			if merr != nil {
				continue
			}
			_, err = fmt.Fprintf(w, "data: %s\n\n", data)
		}
		if err == nil {
			err = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}
