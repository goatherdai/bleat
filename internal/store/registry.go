package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// RepoEntry names one registered canonical store: the local clone path and the
// remote it pushes/pulls from.
type RepoEntry struct {
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
}

// Registry is the user-level central config (~/.bleat/config.json) mapping a
// repo-id to its canonical store location. The repo-id travels with the repo
// (committed in .issues/config.json); the registry resolves it to a
// machine-local path so cross-location and multi-machine filing work.
type Registry struct {
	Repos map[string]RepoEntry `json:"repos"`
}

// bleatHome is the base directory for bleat's user-level files. BLEAT_HOME
// overrides the OS home dir (test seam; see BLEAT_GITHUB_API_BASE for the same
// pattern). Defaults to ~ so the central config lives at ~/.bleat/config.json.
func bleatHome() (string, error) {
	if v := strings.TrimSpace(os.Getenv("BLEAT_HOME")); v != "" {
		return v, nil
	}
	return os.UserHomeDir()
}

// RegistryPath returns the central registry path (~/.bleat/config.json).
func RegistryPath() (string, error) {
	home, err := bleatHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".bleat", "config.json"), nil
}

// LoadRegistry reads the central registry; an absent file yields an empty
// registry (not an error).
func LoadRegistry() (*Registry, error) {
	path, err := RegistryPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Registry{Repos: map[string]RepoEntry{}}, nil
		}
		return nil, err
	}
	r := &Registry{}
	if err := json.Unmarshal(b, r); err != nil {
		return nil, err
	}
	if r.Repos == nil {
		r.Repos = map[string]RepoEntry{}
	}
	return r, nil
}

// Save writes the registry atomically, creating ~/.bleat/ as needed.
func (r *Registry) Save() error {
	path, err := RegistryPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(path, b)
}
