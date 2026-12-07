// Package comments stores review comments and tracked changes in .begbeg/comments.json.
package comments

// Reply is an answer in a comment thread.
type Reply struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Author    string `json:"author"`
	CreatedAt string `json:"createdAt"`
}

// Comment is a comment (Type "comment") or a tracked change (Type "change", with Kind
// "insert" or "delete" and the deleted text in Text). From/To are document offsets.
type Comment struct {
	ID        string  `json:"id"`
	Type      string  `json:"type"`
	Kind      string  `json:"kind,omitempty"`
	File      string  `json:"file"`
	From      int     `json:"from"`
	To        int     `json:"to"`
	Quote     string  `json:"quote"`
	Text      string  `json:"text"`
	Author    string  `json:"author"`
	CreatedAt string  `json:"createdAt"`
	Resolved  bool    `json:"resolved"`
	Replies   []Reply `json:"replies"`
}

// Store reads and replaces the whole list; PUT sends every comment.
type Store interface {
	List(projectDir string) ([]Comment, error)
	Save(projectDir string, comments []Comment) ([]Comment, error)
}
