package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Plan struct {
	Title string     `json:"title"`
	Tasks []PlanTask `json:"tasks"`
}

type PlanTask struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Files       []string `json:"files"`
	DependsOn   []string `json:"depends_on"`
}

type Finding struct {
	Severity string `json:"severity"`
	Title    string `json:"title"`
	File     string `json:"file"`
	Detail   string `json:"detail"`
	Source   string `json:"-"`
}

func (f Finding) Blocking() bool { return strings.EqualFold(f.Severity, "blocking") }

// lastJSONBlock extracts the last ```json fenced block, or the whole text if it is JSON.
func lastJSONBlock(s string) (string, error) {
	i := strings.LastIndex(s, "```json")
	if i < 0 {
		t := strings.TrimSpace(s)
		if strings.HasPrefix(t, "{") {
			return t, nil
		}
		return "", errors.New("no ```json block found")
	}
	rest := s[i+len("```json"):]
	j := strings.Index(rest, "```")
	if j < 0 {
		return "", errors.New("unterminated ```json block")
	}
	return strings.TrimSpace(rest[:j]), nil
}

// ParsePlan extracts and validates the plan JSON from the planner's reply.
func ParsePlan(out string) (*Plan, error) {
	raw, err := lastJSONBlock(out)
	if err != nil {
		return nil, err
	}
	var p Plan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("plan JSON: %w", err)
	}
	return &p, p.Validate()
}

func (p *Plan) Validate() error {
	if strings.TrimSpace(p.Title) == "" {
		return errors.New("plan: missing title")
	}
	if len(p.Tasks) == 0 {
		return errors.New("plan: no tasks")
	}
	ids := map[string]*PlanTask{}
	for i := range p.Tasks {
		t := &p.Tasks[i]
		if t.ID == "" || strings.ContainsAny(t.ID, " /\\:") {
			return fmt.Errorf("plan: task %d has an invalid id %q", i+1, t.ID)
		}
		if ids[t.ID] != nil {
			return fmt.Errorf("plan: duplicate task id %q", t.ID)
		}
		if strings.TrimSpace(t.Description) == "" && strings.TrimSpace(t.Title) == "" {
			return fmt.Errorf("plan: task %q has no title or description", t.ID)
		}
		ids[t.ID] = t
	}
	for _, t := range p.Tasks {
		for _, d := range t.DependsOn {
			if ids[d] == nil {
				return fmt.Errorf("plan: task %q depends on unknown task %q", t.ID, d)
			}
		}
	}
	// Cycle check (DFS).
	color := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch color[id] {
		case 1:
			return fmt.Errorf("plan: dependency cycle through %q", id)
		case 2:
			return nil
		}
		color[id] = 1
		for _, d := range ids[id].DependsOn {
			if err := visit(d); err != nil {
				return err
			}
		}
		color[id] = 2
		return nil
	}
	for _, t := range p.Tasks {
		if err := visit(t.ID); err != nil {
			return err
		}
	}
	return nil
}

func (p *Plan) Task(id string) *PlanTask {
	for i := range p.Tasks {
		if p.Tasks[i].ID == id {
			return &p.Tasks[i]
		}
	}
	return nil
}

// ParseFindings extracts review findings. ok=false if the reply had no parseable block.
func ParseFindings(out, source string) (findings []Finding, ok bool) {
	raw, err := lastJSONBlock(out)
	if err != nil {
		return nil, false
	}
	var v struct {
		Findings []Finding `json:"findings"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil, false
	}
	for i := range v.Findings {
		v.Findings[i].Source = source
	}
	return v.Findings, true
}

// FormatFindings renders findings as a markdown list.
func FormatFindings(fs []Finding) string {
	var b strings.Builder
	for _, f := range fs {
		loc := ""
		if f.File != "" {
			loc = " (`" + f.File + "`)"
		}
		fmt.Fprintf(&b, "- **[%s/%s] %s**%s: %s\n", f.Source, f.Severity, f.Title, loc, f.Detail)
	}
	return b.String()
}

// filesOverlap reports whether two tasks touch a common file.
func filesOverlap(a, b []string) bool {
	set := map[string]bool{}
	for _, f := range a {
		set[strings.TrimPrefix(f, "./")] = true
	}
	for _, f := range b {
		if set[strings.TrimPrefix(f, "./")] {
			return true
		}
	}
	return false
}
