package server

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/begbeglatex/begbeglatex/internal/paths"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

var templates = map[string]bool{
	"blank": true, "article": true, "report": true, "beamer": true, "letter": true,
	"cv": true, "thesis": true, "book": true, "poster": true,
}

// projectID validates the {id} path segment. The store looks it up; this only keeps
// obviously bad values (separators, dot segments) away from it.
func projectID(r *http.Request) (string, error) {
	id := r.PathValue("id")
	if id == "" || len(id) > 128 || id == "." || id == ".." || strings.ContainsAny(id, "/\\\x00") {
		return "", errBadRequest("invalid project id")
	}
	return id, nil
}

// projectDir resolves {id} to the absolute project root.
func (s *Server) projectDir(r *http.Request) (string, string, error) {
	id, err := projectID(r)
	if err != nil {
		return "", "", err
	}
	dir, err := s.d.Projects.Dir(id)
	return id, dir, err
}

// cleanPath validates a client path early, so traversal attempts are refused before any
// store call; the store resolves it again against the real filesystem.
func cleanPath(p string, allowEmpty bool) (string, error) {
	c, err := paths.Clean(p, allowEmpty)
	if err != nil {
		return "", errBadRequest(err.Error())
	}
	return c, nil
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) error {
	list, err := s.d.Projects.List()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, nonNil(list))
	return nil
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) error {
	var body struct{ Name, Template string }
	if err := decodeJSON(w, r, &body, maxJSON); err != nil {
		return err
	}
	if body.Template == "" {
		body.Template = "blank"
	}
	if !templates[body.Template] {
		return errBadRequest("unknown template")
	}
	if err := checkName(body.Name); err != nil {
		return err
	}
	p, err := s.d.Projects.Create(body.Name, body.Template)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, p)
	return nil
}

func checkName(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > 255 {
		return errBadRequest("name must be 1-255 characters")
	}
	return nil
}

func (s *Server) openFolder(w http.ResponseWriter, r *http.Request) error {
	var body struct{ Path string }
	if err := decodeJSON(w, r, &body, maxJSON); err != nil {
		return err
	}
	if body.Path == "" || len(body.Path) > 4096 || strings.ContainsRune(body.Path, 0) {
		return errBadRequest("invalid folder path")
	}
	p, err := s.d.Projects.OpenFolder(body.Path)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, p)
	return nil
}

// importProject streams the uploaded zip to a temp file because the store needs random access.
func (s *Server) importProject(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		return errBadRequest("expected a multipart body")
	}
	var name string
	var tmp *os.File
	defer func() {
		if tmp != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	var size int64
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return multipartErr(err)
		}
		switch {
		case part.FormName() == "name":
			b, err := io.ReadAll(io.LimitReader(part, 1024))
			if err != nil {
				return multipartErr(err)
			}
			name = strings.TrimSpace(string(b))
		case part.FileName() != "" && tmp == nil:
			if tmp, err = os.CreateTemp(s.d.TempDir, "begbeg-import-*.zip"); err != nil {
				return err
			}
			if size, err = io.Copy(tmp, part); err != nil {
				return multipartErr(err)
			}
			if name == "" {
				name = strings.TrimSuffix(part.FileName(), path.Ext(part.FileName()))
			}
		}
		part.Close()
	}
	if tmp == nil {
		return errBadRequest("no zip file in the upload")
	}
	if name == "" {
		name = "Imported project"
	}
	if err := checkName(name); err != nil {
		return err
	}
	p, err := s.d.Projects.Import(name, tmp, size)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, p)
	return nil
}

func multipartErr(err error) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return err
	}
	return errBadRequest("malformed multipart body: " + err.Error())
}

func (s *Server) exportProject(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	p, err := s.d.Projects.Get(id)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": p.Name + ".zip"}))
	if err := s.d.Projects.Export(id, w); err != nil {
		// Headers are gone; the client sees a truncated download.
		s.d.Log.Error("export failed", "project", id, "err", err)
	}
	return nil
}

func (s *Server) removeProject(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	if err := s.d.Projects.Remove(id); err != nil {
		return err
	}
	s.dropWatch(id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) renameProject(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	var body struct{ Name string }
	if err := decodeJSON(w, r, &body, maxJSON); err != nil {
		return err
	}
	if err := checkName(body.Name); err != nil {
		return err
	}
	p, err := s.d.Projects.Rename(id, body.Name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

func (s *Server) duplicateProject(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	p, err := s.d.Projects.Duplicate(id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, p)
	return nil
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	st, err := s.d.Projects.Settings(id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	st, err := s.d.Projects.Settings(id)
	if err != nil {
		return err
	}
	prevFocus := st.FocusFile
	if err := decodeJSON(w, r, &st, maxJSON); err != nil {
		return err
	}
	if st.MainFile, err = cleanPath(st.MainFile, false); err != nil {
		return err
	}
	if st.FocusFile, err = cleanPath(st.FocusFile, true); err != nil {
		return err
	}
	switch st.Engine {
	case project.EngineAuto, project.EngineTectonic, project.EngineLatexmk:
	default:
		return errBadRequest("engine must be auto, tectonic or latexmk")
	}
	st, err = s.d.Projects.PutSettings(id, st)
	if err != nil {
		return err
	}
	if st.FocusFile != prevFocus {
		s.d.Scheduler.SetFocusFile(id, st.FocusFile)
	}
	s.d.Scheduler.Notify(id)
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) tree(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	t, err := s.d.Projects.Tree(id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, nonNil(t))
	return nil
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	rel, err := cleanPath(r.URL.Query().Get("path"), false)
	if err != nil {
		return err
	}
	data, err := s.d.Projects.ReadFile(id, rel)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", contentType(rel, data))
	w.Write(data)
	return nil
}

var textExts = map[string]bool{
	".tex": true, ".bib": true, ".cls": true, ".sty": true, ".bst": true, ".bbx": true, ".cbx": true,
	".dtx": true, ".ins": true, ".ltx": true, ".txt": true, ".md": true, ".csv": true, ".tsv": true,
	".json": true, ".yaml": true, ".yml": true, ".log": true, ".cfg": true, ".def": true, ".fd": true,
	".clo": true, ".tikz": true, ".pgf": true, ".lua": true, ".py": true, ".r": true, ".m": true,
	".html": true, ".htm": true, ".xml": true, ".js": true, ".css": true, ".sh": true, ".gitignore": true,
}

// Only passive types keep their real MIME type; anything a browser could execute (HTML, JS)
// is served as plain text.
var binaryTypes = map[string]string{
	".pdf": "application/pdf", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml", ".eps": "application/postscript",
	".zip": "application/zip",
}

func contentType(rel string, data []byte) string {
	ext := strings.ToLower(path.Ext(rel))
	if textExts[ext] {
		return "text/plain; charset=utf-8"
	}
	if t, ok := binaryTypes[ext]; ok {
		return t
	}
	head := data[:min(len(data), 8192)]
	if utf8.Valid(head) && !strings.ContainsRune(string(head), 0) {
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

func (s *Server) writeFile(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	rel, err := cleanPath(r.URL.Query().Get("path"), false)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFilePut))
	if err != nil {
		return err
	}
	if err := s.d.Projects.WriteFile(id, rel, data); err != nil {
		return err
	}
	s.d.Scheduler.Notify(id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type fileOp struct {
	Path string `json:"path"`
	To   string `json:"to"`
}

func (s *Server) decodeFileOp(w http.ResponseWriter, r *http.Request, needTo bool) (string, fileOp, error) {
	id, err := projectID(r)
	if err != nil {
		return "", fileOp{}, err
	}
	var op fileOp
	if err := decodeJSON(w, r, &op, maxJSON); err != nil {
		return "", op, err
	}
	if op.Path, err = cleanPath(op.Path, false); err != nil {
		return "", op, err
	}
	if needTo {
		if op.To, err = cleanPath(op.To, false); err != nil {
			return "", op, err
		}
	}
	return id, op, nil
}

func (s *Server) fileChanged(w http.ResponseWriter, id string) {
	s.d.Scheduler.Notify(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) error {
	id, op, err := s.decodeFileOp(w, r, false)
	if err != nil {
		return err
	}
	if err := s.d.Projects.Mkdir(id, op.Path); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) moveFile(w http.ResponseWriter, r *http.Request) error {
	id, op, err := s.decodeFileOp(w, r, true)
	if err != nil {
		return err
	}
	if err := s.d.Projects.Move(id, op.Path, op.To); err != nil {
		return err
	}
	s.fileChanged(w, id)
	return nil
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) error {
	id, op, err := s.decodeFileOp(w, r, false)
	if err != nil {
		return err
	}
	if err := s.d.Projects.Delete(id, op.Path); err != nil {
		return err
	}
	s.fileChanged(w, id)
	return nil
}

// upload streams each file part straight into the store; nothing is buffered in memory.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) error {
	id, err := projectID(r)
	if err != nil {
		return err
	}
	dir, err := cleanPath(r.URL.Query().Get("dir"), true)
	if err != nil {
		return err
	}
	if _, err := s.d.Projects.Get(id); err != nil {
		return err
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		return errBadRequest("expected a multipart body")
	}
	stored := []string{}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return multipartErr(err)
		}
		name := part.FileName()
		if name == "" {
			part.Close()
			continue
		}
		if _, err := cleanPath(name, false); err != nil {
			return err
		}
		p, err := s.d.Projects.Upload(id, dir, name, part)
		part.Close()
		if err != nil {
			return err
		}
		stored = append(stored, p)
	}
	if len(stored) > 0 {
		s.d.Scheduler.Notify(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"paths": stored})
	return nil
}
