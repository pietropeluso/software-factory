// Package registry keeps the user-level list of repositories that use the factory,
// so the dashboard can show runs across all of them.
package registry

import (
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"

	"swf/internal/config"
)

type file struct {
	Repos []string `yaml:"repos"`
}

// Path is ~/.config/factory/repos.yaml (next to the global config).
func Path() string { return filepath.Join(filepath.Dir(config.GlobalPath()), "repos.yaml") }

// List returns the registered repositories, sorted.
func List() ([]string, error) {
	b, err := os.ReadFile(Path())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	sort.Strings(f.Repos)
	return f.Repos, nil
}

func save(repos []string) error {
	sort.Strings(repos)
	b, err := yaml.Marshal(file{Repos: repos})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(Path()), 0o755); err != nil {
		return err
	}
	tmp := Path() + ".tmp"
	if err := os.WriteFile(tmp, append([]byte("# Repositories shown by \"factory dashboard\". Managed by factory; safe to edit.\n"), b...), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, Path())
}

// Add registers a repository (no-op if present). Returns true if it was added.
func Add(repo string) (bool, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return false, err
	}
	repos, err := List()
	if err != nil {
		return false, err
	}
	for _, r := range repos {
		if r == abs {
			return false, nil
		}
	}
	return true, save(append(repos, abs))
}

// Remove unregisters a repository. Returns true if it was present.
func Remove(repo string) (bool, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return false, err
	}
	repos, err := List()
	if err != nil {
		return false, err
	}
	out := repos[:0]
	found := false
	for _, r := range repos {
		if r == abs {
			found = true
			continue
		}
		out = append(out, r)
	}
	if !found {
		return false, nil
	}
	return true, save(out)
}
