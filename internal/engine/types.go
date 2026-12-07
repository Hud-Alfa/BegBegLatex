// Package engine detects TeX toolchains and installs Tectonic on demand.
package engine

import "context"

// TectonicInfo describes the managed or found Tectonic binary.
type TectonicInfo struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Path      string `json:"-"`
}

// LatexmkInfo describes a TeX Live latexmk found on the system.
type LatexmkInfo struct {
	Found bool   `json:"found"`
	Path  string `json:"path,omitempty"`
}

// Info is the "engines" object of GET /api/info.
type Info struct {
	Tectonic TectonicInfo `json:"tectonic"`
	Latexmk  LatexmkInfo  `json:"latexmk"`
}

// Progress reports download progress; total is -1 when unknown.
type Progress func(received, total int64)

// Manager finds and installs engines.
type Manager interface {
	Info(ctx context.Context) Info
	// EnsureTectonic returns the path of a verified Tectonic binary, downloading it into
	// <appdata>/engine first if needed. Concurrent calls share one download.
	EnsureTectonic(ctx context.Context, progress Progress) (string, error)
	LatexmkPath() (string, bool)
}
