package server

import (
	"math"

	"github.com/begbeglatex/begbeglatex/internal/compile"
	"net/http"
	"os"
	"strconv"
)

func (s *Server) compile(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	var body struct{ Full bool }
	if err := decodeJSON(w, r, &body, maxJSON); err != nil {
		return err
	}
	if _, err := s.d.Projects.Get(id); err != nil {
		return err
	}
	s.d.Scheduler.CompileNow(id, body.Full)
	w.WriteHeader(http.StatusAccepted)
	return nil
}

func (s *Server) stopCompile(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	s.d.Scheduler.Stop(id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) pdf(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	var p, buildID string
	if v := r.URL.Query().Get("v"); v != "" {
		var ok bool
		if p, ok = s.d.Scheduler.BuildPDF(id, v); !ok {
			return errNotFound("build " + strconv.Quote(v) + " is no longer kept")
		}
		buildID = v
	} else {
		var ok bool
		if p, buildID, ok = s.d.Scheduler.LastPDF(id); !ok {
			return errNotFound("no PDF has been built yet")
		}
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	h := w.Header()
	// The UI renders the bytes with pdf.js; opened directly, the sandbox keeps any PDF
	// script inert.
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Content-Type", "application/pdf")
	h.Set("X-BegBeg-Build", buildID)
	http.ServeContent(w, r, "output.pdf", st.ModTime(), f)
	return nil
}

// compileStatus lets a reconnecting UI catch up on compile events it missed.
func (s *Server) compileStatus(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	if _, err := s.d.Projects.Get(id); err != nil {
		return err
	}
	st := s.d.Scheduler.Status(id)
	state := string(st.State)
	if state == "" {
		state = string(compile.StateIdle)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"state":      state,
		"phase":      string(st.Phase),
		"buildId":    st.BuildID,
		"durationMs": st.DurationMs,
		"counts":     st.Counts,
		// Empty until a build succeeded; /pdf?v= takes it.
		"lastGoodBuildId": st.LastGoodBuildID,
	})
	return nil
}

func (s *Server) log(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	res, ok := s.d.Scheduler.LastResult(id)
	if !ok {
		return errNotFound("no compile has finished yet")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"raw":     res.Log,
		"entries": nonNil(res.Entries),
	})
	return nil
}

// synctexForward answers in PDF points measured from the page's top-left corner.
func (s *Server) synctexForward(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	file, err := cleanPath(q.Get("file"), false)
	if err != nil {
		return err
	}
	line, err := intParam(q.Get("line"), "line", 1, true)
	if err != nil {
		return err
	}
	col, err := intParam(q.Get("col"), "col", 0, false)
	if err != nil {
		return err
	}
	box, err := s.d.Scheduler.Forward(id, file, line, col)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, box)
	return nil
}

func (s *Server) synctexInverse(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	page, err := intParam(q.Get("page"), "page", 1, true)
	if err != nil {
		return err
	}
	x, err := floatParam(q.Get("x"), "x")
	if err != nil {
		return err
	}
	y, err := floatParam(q.Get("y"), "y")
	if err != nil {
		return err
	}
	pos, err := s.d.Scheduler.Inverse(id, page, x, y)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, pos)
	return nil
}

func intParam(v, name string, min int, required bool) (int, error) {
	if v == "" && !required {
		return min, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > 10_000_000 {
		return 0, errBadRequest(name + " must be an integer >= " + strconv.Itoa(min))
	}
	return n, nil
}

func floatParam(v, name string) (float64, error) {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1e6 {
		return 0, errBadRequest(name + " must be a number")
	}
	return f, nil
}
