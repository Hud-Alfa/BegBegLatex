package server

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"
)

// Watches are tied to the SSE stream of the tab that asked for them, so a tab closed without
// POST .../unwatch does not keep a project polled forever. Each stream gets a client ID in
// its first event (SSE id field, so a reconnecting EventSource sends it back as
// Last-Event-ID). Watch requests that carry it in ClientHeader belong to that client and are
// released when its stream is gone for watchGrace; requests without it belong to the shared
// owner "", released once no stream at all has been open for watchGrace.

func newClientID() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// connectClient registers an SSE stream and returns its client ID, reusing lastID when that
// client is still known (a reconnect within the grace period).
func (s *Server) connectClient(lastID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := lastID
	_, pending := s.releases[id]
	if id == "" || (s.streams[id] == 0 && !pending) {
		id = newClientID()
	}
	s.cancelRelease(id)
	s.cancelRelease("")
	s.streams[id]++
	return id
}

func (s *Server) disconnectClient(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[id]--; s.streams[id] > 0 {
		return
	}
	delete(s.streams, id)
	s.scheduleRelease(id)
	if len(s.streams) == 0 {
		s.scheduleRelease("")
	}
}

// scheduleRelease and cancelRelease are called with s.mu held.
func (s *Server) scheduleRelease(owner string) {
	if _, ok := s.releases[owner]; ok {
		return
	}
	var t *time.Timer
	t = time.AfterFunc(s.watchGrace, func() {
		s.mu.Lock()
		if s.releases[owner] != t {
			s.mu.Unlock()
			return // cancelled or replaced meanwhile
		}
		delete(s.releases, owner)
		held := s.watched[owner]
		delete(s.watched, owner)
		s.mu.Unlock()
		s.unwatchAll(held)
	})
	s.releases[owner] = t
}

func (s *Server) cancelRelease(owner string) {
	if t, ok := s.releases[owner]; ok {
		t.Stop()
		delete(s.releases, owner)
	}
}

func (s *Server) unwatchAll(held map[string]int) {
	for id, n := range held {
		for range n {
			s.d.Projects.Unwatch(id)
		}
	}
}

// watchOwner returns the client a watch request belongs to; unknown IDs fall back to the
// shared owner. Called with s.mu held.
func (s *Server) watchOwner(r *http.Request) string {
	id := r.Header.Get(ClientHeader)
	if _, pending := s.releases[id]; id != "" && (s.streams[id] > 0 || pending) {
		return id
	}
	return ""
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	if err := s.d.Projects.Watch(id); err != nil {
		return err
	}
	s.mu.Lock()
	owner := s.watchOwner(r)
	if s.watched[owner] == nil {
		s.watched[owner] = map[string]int{}
	}
	s.watched[owner][id]++
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// unwatch is tolerant of extra calls: a tab may unwatch after the project was deleted, or
// after its watches were already released.
func (s *Server) unwatch(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	held := false
	for _, owner := range []string{s.watchOwner(r), ""} {
		if m := s.watched[owner]; m[id] > 0 {
			if m[id]--; m[id] == 0 {
				delete(m, id)
			}
			held = true
			break
		}
	}
	s.mu.Unlock()
	if held {
		s.d.Projects.Unwatch(id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// dropWatch releases every watch held on a removed project.
func (s *Server) dropWatch(id string) {
	s.mu.Lock()
	n := 0
	for _, m := range s.watched {
		n += m[id]
		delete(m, id)
	}
	s.mu.Unlock()
	s.unwatchAll(map[string]int{id: n})
}
