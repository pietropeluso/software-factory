// Package prompts provides each role's base prompt: built in, overridable per repo
// with .factory/prompts/<role>.md.
package prompts

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed templates/*.md
var builtin embed.FS

// Role returns the prompt for a role, preferring the repository override.
func Role(repo, role string) (string, error) {
	if b, err := os.ReadFile(filepath.Join(repo, ".factory", "prompts", role+".md")); err == nil {
		return string(b), nil
	}
	b, err := builtin.ReadFile("templates/" + role + ".md")
	if err != nil {
		return "", fmt.Errorf("no prompt for role %q", role)
	}
	return string(b), nil
}

// Builtin returns the embedded prompt (used by "factory init --prompts").
func Builtin(role string) string {
	b, _ := builtin.ReadFile("templates/" + role + ".md")
	return string(b)
}

// Builder composes a prompt from the role instructions and context sections.
type Builder struct{ b strings.Builder }

func New(base string) *Builder {
	p := &Builder{}
	p.b.WriteString(strings.TrimSpace(base))
	p.b.WriteString("\n")
	return p
}

// Section adds a titled context section; empty content is skipped.
func (p *Builder) Section(title, content string) *Builder {
	content = strings.TrimSpace(content)
	if content == "" {
		return p
	}
	fmt.Fprintf(&p.b, "\n\n---\n\n## %s\n\n%s\n", title, content)
	return p
}

func (p *Builder) String() string { return p.b.String() }
