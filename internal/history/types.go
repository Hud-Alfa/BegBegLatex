// Package history keeps text snapshots of a project in .begbeg/history.
package history

// Snapshot is one entry of GET .../history.
type Snapshot struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	CreatedAt string `json:"createdAt"` // RFC 3339
	Auto      bool   `json:"auto"`
}

// RestoreResult lists restored paths and the snapshot taken just before restoring.
type RestoreResult struct {
	Restored []string `json:"restored"`
	BackupID string   `json:"backupId"`
}

// Store works on an absolute project root.
type Store interface {
	List(projectDir string) ([]Snapshot, error)
	Create(projectDir, label string) (Snapshot, error)
	// Auto takes a snapshot unless one was taken recently or nothing changed; ok reports which.
	Auto(projectDir string) (snap Snapshot, ok bool, err error)
	// Files returns the snapshot's text files keyed by project-relative path.
	Files(projectDir, id string) (map[string]string, error)
	Restore(projectDir, id string) (RestoreResult, error)
}
