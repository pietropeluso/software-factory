package prompts

import (
	"strings"
	"testing"
)

// Structural checks only: wording is free to change, the shape every role relies on is not.
func TestBuiltinTemplates(t *testing.T) {
	roles := map[string]string{
		"spec":        "Product/Spec",
		"planner":     "Architect/Planner",
		"implementer": "Implementer",
		"tester":      "Tester",
		"reviewer":    "Code Reviewer",
		"security":    "Security Reviewer",
		"docs":        "Documentation",
	}
	for role, name := range roles {
		t.Run(role, func(t *testing.T) {
			s := Builtin(role)
			first, _, _ := strings.Cut(s, "\n")
			if want := "You are the **" + name + "** role in an automated software factory."; first != want {
				t.Errorf("first line = %q, want %q", first, want)
			}
			last := -1
			for _, h := range []string{"\n## Inputs\n", "\n## Rules\n", "\n## Output\n"} {
				i := strings.Index(s, h)
				if i <= last {
					t.Errorf("heading %q is missing or out of order", strings.TrimSpace(h))
				}
				last = i
			}
			for _, p := range []string{"{{", "}}", "%s"} {
				if strings.Contains(s, p) {
					t.Errorf("template contains placeholder %q", p)
				}
			}
		})
	}
}
