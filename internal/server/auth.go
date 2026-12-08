package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Launch nonces (docs/CONTRACT.md, "Auth"): the browser is opened at /#n=<nonce> and the UI
// trades the nonce once for the session token. Only the nonce ever appears in argv.
const (
	nonceTTL       = 60 * time.Second
	maxNonces      = 64
	sessionPerMin  = 10
	sessionPath    = "/api/session"
	launchNonceLen = 16
)

var (
	errTooManyNonces = &apiError{http.StatusTooManyRequests, "rate_limited", "too many pending launch nonces"}
	errBadNonce      = &apiError{http.StatusUnauthorized, "unauthorized", "launch link expired or already used; open BegBegLatex from the app again"}
)

// validNonce reports whether n has the shape NewLaunchNonce gives: lower-case hex.
func validNonce(n string) bool {
	if len(n) != 2*launchNonceLen {
		return false
	}
	for _, c := range n {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type nonces struct {
	mu      sync.Mutex
	pending map[string]time.Time // nonce -> expiry
	// Token bucket for POST /api/session, refilled at sessionPerMin per minute.
	tokens float64
	last   time.Time
}

// LaunchURL is the address the browser is opened at. The fragment never reaches the server,
// a Referer or a log.
func LaunchURL(port int, nonce string) string {
	return "http://127.0.0.1:" + strconv.Itoa(port) + "/#n=" + nonce
}

// NewLaunchNonce mints a single-use nonce that POST /api/session accepts for nonceTTL.
func (s *Server) NewLaunchNonce() (string, error) {
	var b [launchNonceLen]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	n := hex.EncodeToString(b[:])
	now := s.now()
	s.nonces.mu.Lock()
	defer s.nonces.mu.Unlock()
	for k, exp := range s.nonces.pending {
		if !now.Before(exp) {
			delete(s.nonces.pending, k)
		}
	}
	if len(s.nonces.pending) >= maxNonces {
		return "", errTooManyNonces
	}
	s.nonces.pending[n] = now.Add(nonceTTL)
	return n, nil
}

// redeemNonce consumes n. A nonce is gone after its first presentation, valid or not.
func (s *Server) redeemNonce(n string) bool {
	s.nonces.mu.Lock()
	defer s.nonces.mu.Unlock()
	exp, ok := s.nonces.pending[n]
	if !ok {
		return false
	}
	delete(s.nonces.pending, n)
	return s.now().Before(exp)
}

func (s *Server) allowSessionAttempt() bool {
	now := s.now()
	b := &s.nonces
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.IsZero() {
		b.tokens = sessionPerMin
	} else {
		b.tokens += now.Sub(b.last).Minutes() * sessionPerMin
		if b.tokens > sessionPerMin {
			b.tokens = sessionPerMin
		}
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (s *Server) authorized(r *http.Request) bool {
	tok := r.Header.Get(TokenHeader)
	return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.d.Token)) == 1
}

// session is the only unauthenticated API route.
func (s *Server) session(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Nonce string `json:"nonce"`
	}
	if err := decodeJSON(w, r, &body, 4<<10); err != nil {
		return err
	}
	// Malformed nonces cannot match, so they are turned away without using up the attempts
	// a page with a real launch link needs.
	if !validNonce(body.Nonce) {
		return errBadNonce
	}
	if !s.allowSessionAttempt() {
		w.Header().Set("Retry-After", "60")
		return &apiError{http.StatusTooManyRequests, "rate_limited", "too many session attempts; try again in a minute"}
	}
	if !s.redeemNonce(body.Nonce) {
		return errBadNonce
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": s.d.Token})
	return nil
}

func (s *Server) launchNonce(w http.ResponseWriter, r *http.Request) error {
	n, err := s.NewLaunchNonce()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"nonce": n})
	return nil
}
