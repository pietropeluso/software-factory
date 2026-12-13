package dashboard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"swf/internal/config"
	"swf/internal/state"
)

type TaskView struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Files       []string `json:"files"`
	DependsOn   []string `json:"depends_on"`
	Status      string   `json:"status"`
}

type RoleView struct {
	Role     string    `json:"role"`
	Enabled  bool      `json:"enabled"`
	Agent    string    `json:"agent"`
	Model    string    `json:"model"`
	Effort   string    `json:"effort,omitempty"`
	Status   string    `json:"status"` // not_started | running | done | failed | disabled
	Calls    int       `json:"calls"`
	Started  time.Time `json:"started,omitempty"`
	Finished time.Time `json:"finished,omitempty"`
	LastLog  string    `json:"last_log,omitempty"`
	Error    string    `json:"error,omitempty"`
}

type Detail struct {
	Card
	RepoPath   string     `json:"repo_path"`
	RepoName   string     `json:"repo_name"`
	BaseBranch string     `json:"base_branch"`
	Worktree   string     `json:"worktree"`
	Input      string     `json:"input"`
	Tasks      []TaskView `json:"tasks"`
	Roles      []RoleView `json:"roles"`
	Open       string     `json:"open_findings,omitempty"`
	Minor      string     `json:"minor_findings,omitempty"`
	Artifacts  []string   `json:"artifacts"`
	Logs       []string   `json:"logs"`
	Actions    []string   `json:"actions"`
}

// Viewable artifacts, in display order.
var artifactOrder = []string{"request.md", "spec.md", "plan.md", "tests.log", "review.md", "security.md",
	"open-findings.md", "minor-findings.md", "pr-body.md", "worker.log"}

func BuildDetail(repoPath string, st *state.State) *Detail {
	d := &Detail{
		Card: CardFor(RepoKey(repoPath), st), RepoPath: repoPath, RepoName: filepath.Base(repoPath),
		BaseBranch: st.BaseBranch, Worktree: st.Worktree,
		Tasks: []TaskView{}, Roles: []RoleView{}, Artifacts: []string{}, Logs: []string{},
	}
	switch st.Input.Kind {
	case "issue":
		d.Input = "GitHub issue #" + itoa(st.Input.Issue)
	case "spec":
		d.Input = "Spec file " + st.Input.Path
	default:
		d.Input = st.Input.Text
	}
	// Tasks, in plan order.
	var plan struct {
		Tasks []TaskView `json:"tasks"`
	}
	if b, err := os.ReadFile(st.Path("plan.json")); err == nil && json.Unmarshal(b, &plan) == nil {
		for _, t := range plan.Tasks {
			if ts := st.Tasks[t.ID]; ts != nil {
				t.Status = ts.Status
			} else {
				t.Status = state.TaskPending
			}
			d.Tasks = append(d.Tasks, t)
		}
	}
	// Roles, with the configuration the run uses.
	cfg, _ := config.Load(repoPath, st.Sets)
	for _, role := range config.Roles {
		rv := RoleView{Role: role, Enabled: true, Status: "not_started"}
		if cfg != nil {
			rc := cfg.Roles[role]
			rv.Agent, rv.Model, rv.Effort, rv.Enabled = rc.Agent, rc.Model, rc.Effort, rc.IsEnabled()
		}
		if rs := st.Roles[role]; rs != nil {
			rv.Agent, rv.Model, rv.Status, rv.Calls = rs.Agent, rs.Model, rs.Status, rs.Calls
			if rs.Effort != "" {
				rv.Effort = rs.Effort
			}
			rv.Started, rv.Finished, rv.LastLog, rv.Error = rs.Started, rs.Finished, rs.LastLog, rs.Error
		} else if !rv.Enabled {
			rv.Status = "disabled"
		}
		d.Roles = append(d.Roles, rv)
	}
	if st.Status == state.StatusGated && st.Gate != nil && st.Gate.Kind == state.GateFixLimit {
		d.Open = st.ReadArtifact("open-findings.md")
	}
	d.Minor = strings.TrimSpace(st.ReadArtifact("minor-findings.md"))
	for _, name := range artifactOrder {
		if _, err := os.Stat(st.Path(name)); err == nil {
			d.Artifacts = append(d.Artifacts, name)
		}
	}
	if entries, err := os.ReadDir(st.LogsDir()); err == nil {
		for _, e := range entries {
			d.Logs = append(d.Logs, e.Name())
		}
		sort.Strings(d.Logs)
	}
	d.Actions = actionsFor(st)
	return d
}

func actionsFor(st *state.State) []string {
	switch {
	case st.Status == state.StatusGated:
		if st.Gate != nil && st.Gate.Kind == state.GateBudget {
			return []string{"approve", "abort"}
		}
		return []string{"approve", "revise", "abort"}
	case st.Interrupted(), st.Status == state.StatusFailed:
		return []string{"resume", "abort"}
	case st.Status == state.StatusRunning:
		return []string{"abort"}
	}
	return nil
}
