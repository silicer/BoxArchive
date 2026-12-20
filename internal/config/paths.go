// Package config handles portable storage path resolution, persistent app
// state, subscription metadata, and form input validation.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const EnvDataDir = "BOXARCHIVE_DATA_DIR"

// Paths resolves all portable on-disk locations under data/.
type Paths struct {
	dataDir string
	exeDir  string
}

// ResolvePaths determines the portable data/ directory and executable directory.
// Priority:
// 1. BOXARCHIVE_DATA_DIR environment variable (cleaned absolute path)
// 2. <cwd>/data when running as an ephemeral `go run` binary under temp dir
// 3. <exeDir>/data alongside the application binary
func ResolvePaths() (*Paths, error) {
	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("resolve working directory: %w", err)
	}
	return resolvePathsWith(os.Getenv(EnvDataDir), exePath, os.TempDir(), cwd)
}

func resolvePathsWith(envDir, exePath, tempDir, cwd string) (*Paths, error) {
	exeDir := filepath.Dir(exePath)
	if trimmed := strings.TrimSpace(envDir); trimmed != "" {
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", EnvDataDir, err)
		}
		return &Paths{dataDir: filepath.Clean(abs), exeDir: exeDir}, nil
	}
	if isGoRunBinary(exePath, tempDir) {
		return &Paths{
			dataDir: filepath.Clean(filepath.Join(cwd, "data")),
			exeDir:  cwd,
		}, nil
	}
	return &Paths{
		dataDir: filepath.Clean(filepath.Join(exeDir, "data")),
		exeDir:  exeDir,
	}, nil
}

// NewPaths constructs Paths anchored at an explicit dataDir (useful for tests).
func NewPaths(dataDir string) *Paths {
	clean := filepath.Clean(dataDir)
	return &Paths{
		dataDir: clean,
		exeDir:  filepath.Dir(clean),
	}
}

func isGoRunBinary(exePath, tempDir string) bool {
	cleanExe := filepath.Clean(exePath)
	cleanTmp := filepath.Clean(tempDir)
	if cleanTmp == "" || cleanTmp == "." {
		return strings.Contains(cleanExe, "go-build")
	}
	rel, err := filepath.Rel(cleanTmp, cleanExe)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return strings.Contains(cleanExe, "go-build")
	}
	return strings.Contains(cleanExe, string(filepath.Separator)+"go-build")
}

// DataDir returns the root portable data directory.
func (p *Paths) DataDir() string { return p.dataDir }

// ExeDir returns the directory used to look for a colocated sing-box binary.
func (p *Paths) ExeDir() string { return p.exeDir }

// StateFile returns the path to the JSON application state file.
func (p *Paths) StateFile() string { return filepath.Join(p.dataDir, "state.json") }

// ProfilesDir returns the directory containing cached subscription configs.
func (p *Paths) ProfilesDir() string { return filepath.Join(p.dataDir, "profiles") }

// WorkDir returns the portable working directory passed to `sing-box run -D`.
func (p *Paths) WorkDir() string { return filepath.Join(p.dataDir, "work") }

// CoresDir returns the directory containing downloaded sing-box kernel versions.
func (p *Paths) CoresDir() string { return filepath.Join(p.dataDir, "cores") }

// CoreDir returns the portable directory for a downloaded sing-box release tag.
func (p *Paths) CoreDir(tag string) string {
	return filepath.Join(p.CoresDir(), sanitizeCoreTag(tag))
}

// CoreBinaryName returns the platform sing-box executable file name.
func CoreBinaryName() string {
	if runtime.GOOS == "windows" {
		return "sing-box.exe"
	}
	return "sing-box"
}

// CoreBinaryPath returns the expected executable path for a downloaded release tag.
func (p *Paths) CoreBinaryPath(tag string) string {
	return filepath.Join(p.CoreDir(tag), CoreBinaryName())
}

// ProfilePath returns the active config file path for subscription id.
func (p *Paths) ProfilePath(id string) string {
	return filepath.Join(p.ProfilesDir(), sanitizeID(id)+".json")
}

// RawProfilePath returns the cached un-preprocessed subscription payload path for id.
func (p *Paths) RawProfilePath(id string) string {
	return filepath.Join(p.ProfilesDir(), sanitizeID(id)+".raw")
}

// BackupPath returns the rollback backup config file path for subscription id.
func (p *Paths) BackupPath(id string) string {
	return filepath.Join(p.ProfilesDir(), sanitizeID(id)+".bak.json")
}

// TempPath returns a temporary staging file path for validating subscription id.
func (p *Paths) TempPath(id string) string {
	return filepath.Join(p.ProfilesDir(), sanitizeID(id)+".tmp.json")
}

// RuntimeConfigPath returns the temporary runtime config path executed by sing-box.
func (p *Paths) RuntimeConfigPath(subID string) string {
	return filepath.Join(p.WorkDir(), "runtime-"+sanitizeID(subID)+".json")
}

// EnsureDirs creates the portable data, profiles, work, and cores directories.
func (p *Paths) EnsureDirs() error {
	for _, dir := range []string{p.dataDir, p.ProfilesDir(), p.WorkDir(), p.CoresDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	return nil
}

func sanitizeCoreTag(tag string) string {
	trimmed := strings.TrimSpace(tag)
	var b strings.Builder
	for _, r := range trimmed {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := strings.TrimLeft(b.String(), ".")
	s = strings.ReplaceAll(s, "..", "_")
	if s == "" || strings.Trim(s, "._-") == "" {
		return "core"
	}
	return s
}

func sanitizeID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}
