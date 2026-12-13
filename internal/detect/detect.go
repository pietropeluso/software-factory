// Package detect guesses a repository's build, lint and test commands.
package detect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"swf/internal/config"
)

// Commands returns detected commands, with explicit config taking precedence per field.
func Commands(dir string, explicit config.Commands) config.Commands {
	d := detect(dir)
	if explicit.Build != "" {
		d.Build = explicit.Build
	}
	if explicit.Lint != "" {
		d.Lint = explicit.Lint
	}
	if explicit.Test != "" {
		d.Test = explicit.Test
	}
	return d
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func detect(dir string) config.Commands {
	var c config.Commands
	// A Makefile with conventional targets wins: it encodes the project's own conventions.
	if b, err := os.ReadFile(filepath.Join(dir, "Makefile")); err == nil {
		targets := makeTargets(string(b))
		if targets["build"] {
			c.Build = "make build"
		}
		if targets["lint"] {
			c.Lint = "make lint"
		}
		if targets["test"] {
			c.Test = "make test"
		}
	}
	var lang config.Commands
	switch {
	case exists(dir, "go.mod"):
		lang = config.Commands{Build: "go build ./...", Lint: "go vet ./...", Test: "go test ./..."}
	case exists(dir, "package.json"):
		lang = nodeCommands(dir)
	case exists(dir, "Cargo.toml"):
		lang = config.Commands{Build: "cargo build", Lint: "cargo clippy -- -D warnings", Test: "cargo test"}
	case exists(dir, "pyproject.toml") || exists(dir, "setup.py"):
		lang = pythonCommands(dir)
	}
	if c.Build == "" {
		c.Build = lang.Build
	}
	if c.Lint == "" {
		c.Lint = lang.Lint
	}
	if c.Test == "" {
		c.Test = lang.Test
	}
	return c
}

var targetRe = regexp.MustCompile(`(?m)^([A-Za-z0-9_.-]+)\s*:([^=]|$)`)

func makeTargets(s string) map[string]bool {
	out := map[string]bool{}
	for _, m := range targetRe.FindAllStringSubmatch(s, -1) {
		out[m[1]] = true
	}
	return out
}

func nodeCommands(dir string) config.Commands {
	pm := "npm"
	switch {
	case exists(dir, "pnpm-lock.yaml"):
		pm = "pnpm"
	case exists(dir, "yarn.lock"):
		pm = "yarn"
	case exists(dir, "bun.lockb") || exists(dir, "bun.lock"):
		pm = "bun"
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	b, _ := os.ReadFile(filepath.Join(dir, "package.json"))
	_ = json.Unmarshal(b, &pkg)
	var c config.Commands
	if _, ok := pkg.Scripts["build"]; ok {
		c.Build = pm + " run build"
	}
	if _, ok := pkg.Scripts["lint"]; ok {
		c.Lint = pm + " run lint"
	}
	if t, ok := pkg.Scripts["test"]; ok && !strings.Contains(t, "no test specified") {
		c.Test = pm + " test"
	}
	return c
}

func pythonCommands(dir string) config.Commands {
	b, _ := os.ReadFile(filepath.Join(dir, "pyproject.toml"))
	s := string(b)
	var c config.Commands
	if strings.Contains(s, "ruff") {
		c.Lint = "ruff check ."
	}
	if strings.Contains(s, "pytest") || exists(dir, "tests") || exists(dir, "pytest.ini") {
		c.Test = "pytest -q"
	}
	return c
}
