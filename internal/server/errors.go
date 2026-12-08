package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"slices"

	"github.com/begbeglatex/begbeglatex/internal/compile"
	"github.com/begbeglatex/begbeglatex/internal/git"
	"github.com/begbeglatex/begbeglatex/internal/paths"
	"github.com/begbeglatex/begbeglatex/internal/prefs"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

// apiError is written as {"code","message"} with its status.
type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.message }

func errBadRequest(msg string) error { return &apiError{http.StatusBadRequest, "bad_request", msg} }
func errForbidden(msg string) error  { return &apiError{http.StatusForbidden, "forbidden", msg} }
func errNotFound(msg string) error   { return &apiError{http.StatusNotFound, "not_found", msg} }
func errConflict(code, msg string) error {
	return &apiError{http.StatusConflict, code, msg}
}

// classify maps store errors to HTTP errors. Unknown errors become 500 with their text: the
// only client is the local user, and the text is what tells them what went wrong.
func classify(err error) *apiError {
	var ae *apiError
	var tooBig *http.MaxBytesError
	var gitErr *git.Error
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.As(err, &tooBig):
		return &apiError{http.StatusRequestEntityTooLarge, "too_large", "request body is too large"}
	// Git and SyncTeX come before the generic cases: ErrNotRepo also wraps project.ErrInvalid.
	case errors.Is(err, git.ErrUnavailable):
		return &apiError{http.StatusServiceUnavailable, "git_unavailable", err.Error()}
	case errors.Is(err, git.ErrUnsafeConfig):
		return &apiError{http.StatusConflict, "unsafe_repo_config", err.Error()}
	case errors.Is(err, git.ErrIdentityMissing):
		return &apiError{http.StatusConflict, "git_identity_missing", err.Error()}
	case errors.Is(err, git.ErrNotRepo):
		return &apiError{http.StatusConflict, "not_a_repo", err.Error()}
	case errors.As(err, &gitErr):
		// Remote operations fail on the far side (network, auth, rejected push); the rest
		// fail on what the user asked for.
		status := http.StatusBadRequest
		if len(gitErr.Args) > 0 && slices.Contains([]string{"push", "pull", "fetch", "ls-remote"}, gitErr.Args[0]) {
			status = http.StatusBadGateway
		}
		return &apiError{status, "git_failed", gitErr.Error()}
	case errors.Is(err, compile.ErrNoSyncTeX), errors.Is(err, compile.ErrNoMatch):
		return &apiError{http.StatusNotFound, "no_synctex", err.Error()}
	case errors.Is(err, paths.ErrUnsafe), errors.Is(err, project.ErrInvalid), errors.Is(err, prefs.ErrInvalid):
		return &apiError{http.StatusBadRequest, "bad_request", err.Error()}
	case errors.Is(err, project.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return &apiError{http.StatusNotFound, "not_found", err.Error()}
	case errors.Is(err, project.ErrExists), errors.Is(err, fs.ErrExist):
		return &apiError{http.StatusConflict, "exists", err.Error()}
	}
	return &apiError{http.StatusInternalServerError, "internal", err.Error()}
}

func writeErr(w http.ResponseWriter, err error) {
	e := classify(err)
	writeJSON(w, e.status, map[string]string{"code": e.code, "message": e.message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

type handlerFunc func(w http.ResponseWriter, r *http.Request) error

func (s *Server) wrap(fn handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			if e := classify(err); e.status >= 500 {
				s.d.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
			}
			writeErr(w, err)
		}
	})
}

// decodeJSON reads a JSON body of at most limit bytes into v. An empty body leaves v unchanged,
// so endpoints with optional bodies accept a bare POST.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return errBadRequest("invalid JSON body: " + err.Error())
	}
	if dec.More() {
		return errBadRequest("invalid JSON body: trailing data")
	}
	return nil
}
