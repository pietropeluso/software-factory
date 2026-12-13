package pipeline

import (
	"strings"
	"testing"

	"swf/internal/prompts"
)

// The examples in the built-in prompts must satisfy the parsers that read agent replies.

var fence = strings.Repeat("`", 3)

// exampleJSON returns the body of the only fenced json block in a prompt.
func exampleJSON(t *testing.T, md string) string {
	t.Helper()
	if n := strings.Count(md, fence+"json"); n != 1 {
		t.Fatalf("want exactly one json fence, found %d", n)
	}
	lines := strings.Split(md, "\n")
	start := -1
	for i, l := range lines {
		switch l = strings.TrimSpace(l); {
		case start < 0 && l == fence+"json":
			start = i + 1
		case start >= 0 && l == fence:
			return strings.Join(lines[start:i], "\n")
		}
	}
	t.Fatal("no complete json block")
	return ""
}

func TestPlannerPromptExample(t *testing.T) {
	ex := exampleJSON(t, prompts.Builtin("planner"))
	p, err := ParsePlan(fence + "json\n" + ex + "\n" + fence)
	if err != nil {
		t.Fatal(err)
	}
	if p.Title == "" {
		t.Error("empty plan title")
	}
	for _, task := range p.Tasks {
		if task.ID == "" || task.Title == "" || task.Description == "" || len(task.Files) == 0 {
			t.Errorf("incomplete example task: %+v", task)
		}
	}
}

func TestReviewPromptExamples(t *testing.T) {
	for _, role := range []string{"reviewer", "security"} {
		t.Run(role, func(t *testing.T) {
			ex := exampleJSON(t, prompts.Builtin(role))
			fs, ok := ParseFindings(fence+"json\n"+ex+"\n"+fence, role)
			if !ok || len(fs) == 0 {
				t.Fatalf("ok=%v, findings=%d", ok, len(fs))
			}
			for _, f := range fs {
				if f.Severity != "blocking" && f.Severity != "minor" {
					t.Errorf("severity %q", f.Severity)
				}
				if f.Title == "" || f.File == "" || f.Detail == "" {
					t.Errorf("incomplete example finding: %+v", f)
				}
			}
		})
	}
}
