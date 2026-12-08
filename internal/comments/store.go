package comments

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/paths"
	"github.com/begbeglatex/begbeglatex/internal/project"
)

const (
	// MaxBytes caps comments.json; a review list is small, so this only stops runaway clients.
	MaxBytes    = 5 << 20
	MaxComments = 5000
	MaxReplies  = 500
	maxTextLen  = 100_000
	maxShortLen = 200
	fileName    = "comments.json"
)

type store struct {
	projects project.Store
	mu       sync.Mutex
}

// NewStore keeps each project's comments in .begbeg/comments.json.
func NewStore(projects project.Store) Store {
	return &store{projects: projects}
}

// readPath returns comments.json only when .begbeg is a real folder and the file is a
// regular file, so a planted link is never read.
func readPath(projectDir string) (string, bool) {
	dir := filepath.Join(projectDir, paths.Reserved)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return "", false
	}
	p := filepath.Join(dir, fileName)
	_, ok := fsutil.RegularFile(p)
	return p, ok
}

func (s *store) List(projectDir string) ([]Comment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []Comment
	p, ok := readPath(projectDir)
	if !ok {
		return []Comment{}, nil
	}
	if _, err := fsutil.ReadJSON(p, &list); err != nil {
		// An unreadable file is treated as empty rather than locking the review panel; the next
		// save replaces it.
		if _, ok := err.(*json.SyntaxError); ok {
			return []Comment{}, nil
		}
		if _, ok := err.(*json.UnmarshalTypeError); ok {
			return []Comment{}, nil
		}
		return nil, err
	}
	out := list[:0]
	for _, c := range list {
		if normalize(&c) == nil {
			out = append(out, c)
		}
	}
	if out == nil {
		out = []Comment{}
	}
	return out, nil
}

func (s *store) Save(projectDir string, list []Comment) ([]Comment, error) {
	if list == nil {
		list = []Comment{}
	}
	if len(list) > MaxComments {
		return nil, fmt.Errorf("%w: at most %d comments", project.ErrInvalid, MaxComments)
	}
	seen := map[string]bool{}
	for i := range list {
		if err := normalize(&list[i]); err != nil {
			return nil, fmt.Errorf("%w: comment %d: %v", project.ErrInvalid, i, err)
		}
		if seen[list[i].ID] {
			return nil, fmt.Errorf("%w: duplicate comment id %q", project.ErrInvalid, list[i].ID)
		}
		seen[list[i].ID] = true
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: comments exceed %d MB", project.ErrInvalid, MaxBytes>>20)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, err := paths.MetaDir(projectDir)
	if err != nil {
		return nil, err
	}
	// The atomic write renames over the target, so a link left at comments.json is replaced, not followed.
	if err := fsutil.WriteFileAtomic(filepath.Join(meta, fileName), append(data, '\n'), 0o644); err != nil {
		return nil, err
	}
	return list, nil
}

func short(name, v string, required bool) error {
	switch {
	case required && v == "":
		return fmt.Errorf("%s is required", name)
	case len(v) > maxShortLen || !utf8.ValidString(v):
		return fmt.Errorf("%s is invalid", name)
	}
	return nil
}

// normalize validates c and fills defaults (empty replies list).
func normalize(c *Comment) error {
	if err := short("id", c.ID, true); err != nil {
		return err
	}
	switch c.Type {
	case "comment":
		c.Kind = ""
	case "change":
		if c.Kind != "insert" && c.Kind != "delete" {
			return fmt.Errorf("change kind must be insert or delete")
		}
	default:
		return fmt.Errorf("type must be comment or change")
	}
	clean, err := paths.Clean(c.File, false)
	if err != nil {
		return fmt.Errorf("file: %v", err)
	}
	c.File = clean
	if c.From < 0 || c.To < c.From {
		return fmt.Errorf("from/to must satisfy 0 <= from <= to")
	}
	if len(c.Quote) > maxTextLen || len(c.Text) > maxTextLen || !utf8.ValidString(c.Quote) || !utf8.ValidString(c.Text) {
		return fmt.Errorf("quote or text is too long")
	}
	if err := short("author", c.Author, false); err != nil {
		return err
	}
	if err := short("createdAt", c.CreatedAt, false); err != nil {
		return err
	}
	if len(c.Replies) > MaxReplies {
		return fmt.Errorf("at most %d replies", MaxReplies)
	}
	if c.Replies == nil {
		c.Replies = []Reply{}
	}
	for _, r := range c.Replies {
		if err := short("reply id", r.ID, true); err != nil {
			return err
		}
		if len(r.Text) > maxTextLen || !utf8.ValidString(r.Text) {
			return fmt.Errorf("reply text is too long")
		}
		if err := short("reply author", r.Author, false); err != nil {
			return err
		}
		if err := short("reply createdAt", r.CreatedAt, false); err != nil {
			return err
		}
	}
	return nil
}
