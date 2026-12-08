package server

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"unicode"

	"github.com/begbeglatex/begbeglatex/internal/comments"
	"github.com/begbeglatex/begbeglatex/internal/git"
)

func (s *Server) watch(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	if err := s.d.Projects.Watch(id); err != nil {
		return err
	}
	s.mu.Lock()
	s.watched[id]++
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// unwatch is tolerant of extra calls: a tab may unwatch after the project was deleted.
func (s *Server) unwatch(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	held := s.watched[id] > 0
	if held {
		s.watched[id]--
		if s.watched[id] == 0 {
			delete(s.watched, id)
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
	n := s.watched[id]
	delete(s.watched, id)
	s.mu.Unlock()
	for range n {
		s.d.Projects.Unwatch(id)
	}
}

// snapID validates the {snap} path segment like projectID does for {id}.
func snapID(r *http.Request) (string, error) {
	id := r.PathValue("snap")
	if id == "" || len(id) > 128 || id == "." || id == ".." || strings.ContainsAny(id, "/\\\x00") {
		return "", errBadRequest("invalid snapshot id")
	}
	return id, nil
}

func (s *Server) listHistory(w http.ResponseWriter, r *http.Request) error {
	_, dir, err := s.projectDir(r)
	if err != nil {
		return err
	}
	list, err := s.d.History.List(dir)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, nonNil(list))
	return nil
}

func (s *Server) createSnapshot(w http.ResponseWriter, r *http.Request) error {
	_, dir, err := s.projectDir(r)
	if err != nil {
		return err
	}
	var body struct{ Label string }
	if err := decodeJSON(w, r, &body, maxJSON); err != nil {
		return err
	}
	if len(body.Label) > 200 {
		return errBadRequest("label is too long")
	}
	snap, err := s.d.History.Create(dir, strings.TrimSpace(body.Label))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, snap)
	return nil
}

func (s *Server) snapshotFiles(w http.ResponseWriter, r *http.Request) error {
	_, dir, err := s.projectDir(r)
	if err != nil {
		return err
	}
	snap, err := snapID(r)
	if err != nil {
		return err
	}
	files, err := s.d.History.Files(dir, snap)
	if err != nil {
		return err
	}
	if files == nil {
		files = map[string]string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": snap, "files": files})
	return nil
}

func (s *Server) restoreSnapshot(w http.ResponseWriter, r *http.Request) error {
	id, dir, err := s.projectDir(r)
	if err != nil {
		return err
	}
	snap, err := snapID(r)
	if err != nil {
		return err
	}
	res, err := s.d.History.Restore(dir, snap)
	if err != nil {
		return err
	}
	res.Restored = nonNil(res.Restored)
	s.d.Scheduler.Notify(id)
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request) error {
	_, dir, err := s.projectDir(r)
	if err != nil {
		return err
	}
	list, err := s.d.Comments.List(dir)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, nonNil(list))
	return nil
}

func (s *Server) saveComments(w http.ResponseWriter, r *http.Request) error {
	_, dir, err := s.projectDir(r)
	if err != nil {
		return err
	}
	var list []comments.Comment
	if err := decodeJSON(w, r, &list, maxComments); err != nil {
		return err
	}
	for _, c := range list {
		if c.File != "" {
			if _, err := cleanPath(c.File, false); err != nil {
				return err
			}
		}
	}
	saved, err := s.d.Comments.Save(dir, nonNil(list))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, nonNil(saved))
	return nil
}

// gitFile and gitCommit are the shapes the UI renders; the git package keeps porcelain detail.
type gitFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	From   string `json:"from,omitempty"`
}

type gitStatus struct {
	IsRepo   bool      `json:"isRepo"`
	Branch   string    `json:"branch,omitempty"`
	Remote   string    `json:"remote,omitempty"`
	Upstream string    `json:"upstream,omitempty"`
	Ahead    int       `json:"ahead"`
	Behind   int       `json:"behind"`
	Files    []gitFile `json:"files"`
}

type gitCommit struct {
	Hash    string `json:"hash"`
	Message string `json:"message"`
	Author  string `json:"author"`
	Date    string `json:"date"`
}

func toGitStatus(st git.Status) gitStatus {
	out := gitStatus{
		IsRepo: st.IsRepo, Branch: st.Branch, Remote: st.Remote, Upstream: st.Upstream,
		Ahead: st.Ahead, Behind: st.Behind, Files: []gitFile{},
	}
	for _, f := range st.Files {
		code := f.Status
		if code == "" {
			code = strings.TrimSpace(f.Index + f.Worktree)
		}
		out.Files = append(out.Files, gitFile{Path: f.Path, Status: code, From: f.From})
	}
	return out
}

func (s *Server) gitDir(r *http.Request) (string, error) {
	if !s.d.Git.Available() {
		return "", &apiError{http.StatusServiceUnavailable, "git_unavailable", "git was not found on this computer"}
	}
	_, dir, err := s.projectDir(r)
	return dir, err
}

func (s *Server) gitStatus(w http.ResponseWriter, r *http.Request) error {
	dir, err := s.gitDir(r)
	if err != nil {
		return err
	}
	st, err := s.d.Git.Status(r.Context(), dir)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toGitStatus(st))
	return nil
}

func (s *Server) gitLog(w http.ResponseWriter, r *http.Request) error {
	dir, err := s.gitDir(r)
	if err != nil {
		return err
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = intParam(v, "limit", 1, true); err != nil {
			return err
		}
		limit = min(limit, 1000)
	}
	log, err := s.d.Git.Log(r.Context(), dir, limit)
	if err != nil {
		return err
	}
	out := make([]gitCommit, 0, len(log))
	for _, c := range log {
		out = append(out, gitCommit{Hash: c.Hash, Message: cmp.Or(c.Subject, c.Message), Author: c.Author, Date: c.Date})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) gitInit(w http.ResponseWriter, r *http.Request) error {
	dir, err := s.gitDir(r)
	if err != nil {
		return err
	}
	st, err := s.d.Git.Init(r.Context(), dir)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toGitStatus(st))
	return nil
}

func (s *Server) gitCommit(w http.ResponseWriter, r *http.Request) error {
	dir, err := s.gitDir(r)
	if err != nil {
		return err
	}
	var body struct{ Message string }
	if err := decodeJSON(w, r, &body, maxJSON); err != nil {
		return err
	}
	msg := strings.TrimSpace(body.Message)
	if msg == "" || len(msg) > 10_000 || strings.ContainsRune(msg, 0) {
		return errBadRequest("commit message must be 1-10000 characters")
	}
	hash, err := s.d.Git.Commit(r.Context(), dir, msg)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"hash": hash})
	return nil
}

func (s *Server) gitRemote(w http.ResponseWriter, r *http.Request) error {
	dir, err := s.gitDir(r)
	if err != nil {
		return err
	}
	var body struct{ URL string }
	if err := decodeJSON(w, r, &body, maxJSON); err != nil {
		return err
	}
	url := strings.TrimSpace(body.URL)
	if err := checkRemoteURL(url); err != nil {
		return err
	}
	st, err := s.d.Git.SetRemote(r.Context(), dir, url)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toGitStatus(st))
	return nil
}

// checkRemoteURL refuses values git would parse as an option, and the ext:: and fd::
// transports, which run commands.
func checkRemoteURL(url string) error {
	if url == "" || len(url) > 2048 || strings.HasPrefix(url, "-") {
		return errBadRequest("invalid remote URL")
	}
	if strings.IndexFunc(url, unicode.IsControl) >= 0 || strings.ContainsAny(url, " \t") {
		return errBadRequest("invalid remote URL")
	}
	lower := strings.ToLower(url)
	if strings.HasPrefix(lower, "ext::") || strings.HasPrefix(lower, "fd::") {
		return errBadRequest("this remote transport is not allowed")
	}
	return nil
}

func (s *Server) gitPush(w http.ResponseWriter, r *http.Request) error {
	return s.gitSync(w, r, s.d.Git.Push)
}

func (s *Server) gitPull(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	if err := s.gitSync(w, r, s.d.Git.Pull); err != nil {
		return err
	}
	s.d.Scheduler.Notify(id)
	return nil
}

func (s *Server) gitSync(w http.ResponseWriter, r *http.Request, run func(ctx context.Context, dir string) (string, error)) error {
	dir, err := s.gitDir(r)
	if err != nil {
		return err
	}
	out, err := run(r.Context(), dir)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"output": out})
	return nil
}
