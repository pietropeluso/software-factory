package pipeline

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"swf/internal/prompts"
)

// Each template's "## Inputs" section must name the context sections stages.go sends to that role.

func TestPromptInputsNameStageSections(t *testing.T) {
	const (
		spec     = "Specification"
		commands = "Build and test commands"
		feedback = "Human feedback to address (takes priority)"
		diff     = "Diff to review"
	)
	inputs := map[string][]string{
		"spec":    {"Request", "Previous specification", feedback},
		"planner": {spec, "Previous plan", feedback, "Your previous reply was rejected"},
		"implementer": {spec, "Overall plan (other tasks may be done by other engineers)", "Your task",
			commands, "Human feedback for this task", "Overall plan", "Your task: resolve a merge conflict",
			"Plan", "Your task: fix these problems", "Human guidance (takes priority)"},
		"tester":   {spec, "Plan", "Changes so far", commands},
		"reviewer": {spec, "Plan", "Test results", diff},
		"security": {spec, diff},
		"docs":     {spec, "Change (diff)"},
	}

	listed := map[string]bool{}
	for role, titles := range inputs {
		_, rest, ok := strings.Cut(prompts.Builtin(role), "\n## Inputs\n")
		if !ok {
			t.Fatalf("%s: no Inputs section", role)
		}
		body, _, _ := strings.Cut(rest, "\n## ")
		body = strings.Join(strings.Fields(body), " ")
		for _, title := range titles {
			listed[title] = true
			if !strings.Contains(body, `"`+title+`"`) {
				t.Errorf("%s: Inputs does not name %q", role, title)
			}
		}
	}

	// A title added or renamed in stages.go must be reflected in the table above.
	src, err := os.ReadFile("stages.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`\.Section\("([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		seen[m[1]] = true
		if !listed[m[1]] {
			t.Errorf("stages.go sends %q, which no template's Inputs covers", m[1])
		}
	}
	// The planner's retry section is appended by hand rather than through Section.
	const retry = "Your previous reply was rejected"
	seen[retry] = strings.Contains(string(src), "## "+retry)
	for title := range listed {
		if !seen[title] {
			t.Errorf("Inputs table lists %q, which stages.go no longer sends", title)
		}
	}
}
