package pipeline

import (
	"strings"
	"testing"
)

func TestParsePlan(t *testing.T) {
	ok := "## Design\nx\n```json\n{\"title\":\"T\",\"tasks\":[{\"id\":\"a\",\"title\":\"A\",\"files\":[\"x\"]},{\"id\":\"b\",\"title\":\"B\",\"depends_on\":[\"a\"]}]}\n```\n"
	p, err := ParsePlan(ok)
	if err != nil || len(p.Tasks) != 2 {
		t.Fatalf("valid plan rejected: %v", err)
	}
	bad := map[string]string{
		"no json":   "just text",
		"cycle":     "```json\n{\"title\":\"T\",\"tasks\":[{\"id\":\"a\",\"title\":\"A\",\"depends_on\":[\"b\"]},{\"id\":\"b\",\"title\":\"B\",\"depends_on\":[\"a\"]}]}\n```",
		"unknown":   "```json\n{\"title\":\"T\",\"tasks\":[{\"id\":\"a\",\"title\":\"A\",\"depends_on\":[\"z\"]}]}\n```",
		"duplicate": "```json\n{\"title\":\"T\",\"tasks\":[{\"id\":\"a\",\"title\":\"A\"},{\"id\":\"a\",\"title\":\"B\"}]}\n```",
		"no title":  "```json\n{\"tasks\":[{\"id\":\"a\",\"title\":\"A\"}]}\n```",
	}
	for name, s := range bad {
		if _, err := ParsePlan(s); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestParseFindings(t *testing.T) {
	out := "Looks mostly fine.\n```json\n{\"findings\":[{\"severity\":\"blocking\",\"title\":\"bug\"},{\"severity\":\"minor\",\"title\":\"nit\"}]}\n```"
	fs, ok := ParseFindings(out, "reviewer")
	if !ok || len(fs) != 2 || !fs[0].Blocking() || fs[1].Blocking() {
		t.Fatalf("got %+v ok=%v", fs, ok)
	}
	if !strings.Contains(FormatFindings(fs), "[reviewer/blocking] bug") {
		t.Errorf("format: %s", FormatFindings(fs))
	}
	if _, ok := ParseFindings("no json here", "x"); ok {
		t.Errorf("expected ok=false")
	}
}
