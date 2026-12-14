package dashboard

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"swf/internal/config"
	"swf/internal/github"
	"swf/internal/registry"
	"swf/internal/state"
)

// Column is a kanban column.
type Column struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Hint  string `json:"hint"`
}

// Columns in display order. "Needs you" comes first so waiting work is never missed.
var Columns = []Column{
	{"needs_you", "Needs you", "Waiting for your approval or guidance"},
	{"planning", "Spec & plan", "Writing the specification and task plan"},
	{"coding", "Coding", "Implementing tasks or fixing findings"},
	{"testing", "Testing", "Writing tests and running build, lint and test"},
	{"review", "Review", "Code review, security review and docs"},
	{"shipping", "Opening PR", "Pushing the branch and opening the pull request"},
	{"done", "PR open", "Pull request opened"},
	{"merged", "Merged", "Pull request merged into the base branch"},
	{"stopped", "Failed / stopped", "Failed, interrupted or aborted"},
}

// ColumnFor maps a run to its kanban column.
func ColumnFor(st *state.State) string {
	switch {
	case st.Interrupted():
		return "stopped"
	case st.Status == state.StatusGated:
		return "needs_you"
	case st.Status == state.StatusDone:
		return "done"
	case st.Status == state.StatusFailed || st.Status == state.StatusAborted:
		return "stopped"
	}
	switch st.Stage {
	case state.StageIntake, state.StageSpec, state.StagePlan:
		return "planning"
	case state.StageImplement, state.StageFix:
		return "coding"
	case state.StageTest:
		return "testing"
	case state.StageReview, state.StageDocs:
		return "review"
	default:
		return "shipping"
	}
}

// Card is the summary of one run.
type Card struct {
	Repo        string    `json:"repo"`
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Column      string    `json:"column"`
	Status      string    `json:"status"`
	Stage       string    `json:"stage"`
	Activity    string    `json:"activity"`
	GateKind    string    `json:"gate_kind,omitempty"`
	GateMessage string    `json:"gate_message,omitempty"`
	Error       string    `json:"error,omitempty"`
	PRURL       string    `json:"pr_url,omitempty"`
	Branch      string    `json:"branch"`
	TasksDone   int       `json:"tasks_done"`
	TasksTotal  int       `json:"tasks_total"`
	FixRounds   int       `json:"fix_rounds"`
	Tokens      int       `json:"tokens"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
}

// RepoLane is one swimlane.
type RepoLane struct {
	Key   string `json:"key"`
	Path  string `json:"path"`
	Name  string `json:"name"`
	Error string `json:"error,omitempty"`
	Runs  []Card `json:"runs"`
}

type Snapshot struct {
	Columns []Column   `json:"columns"`
	Repos   []RepoLane `json:"repos"`
}

// RepoKey is a short stable id for a repository path.
func RepoKey(path string) string {
	h := sha1.Sum([]byte(path))
	return hex.EncodeToString(h[:])[:10]
}

const maxRunsPerRepo = 60

// Build reads every registered repository's runs.
func Build() (*Snapshot, error) {
	repos, err := registry.List()
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Columns: Columns, Repos: []RepoLane{}}
	for _, path := range repos {
		lane := RepoLane{Key: RepoKey(path), Path: path, Name: filepath.Base(path), Runs: []Card{}}
		if _, err := os.Stat(path); err != nil {
			lane.Error = "repository not found (remove it with: factory dashboard remove " + path + ")"
			snap.Repos = append(snap.Repos, lane)
			continue
		}
		runs, err := state.List(path)
		if err != nil {
			lane.Error = err.Error()
		}
		for i, st := range runs {
			if i >= maxRunsPerRepo {
				break
			}
			lane.Runs = append(lane.Runs, CardFor(lane.Key, st))
		}
		snap.Repos = append(snap.Repos, lane)
	}
	return snap, nil
}

func CardFor(repoKey string, st *state.State) Card {
	c := Card{
		Repo: repoKey, ID: st.ID, Title: st.Title, Column: ColumnFor(st), Status: st.Status,
		Stage: st.Stage, Error: st.Error, PRURL: st.PRURL, Branch: st.Branch,
		TasksTotal: len(st.Tasks), FixRounds: st.FixIter, Tokens: st.Usage.Total(),
		Created: st.Created, Updated: st.Updated,
	}
	if c.Title == "" {
		c.Title = st.ID
	}
	if st.Interrupted() {
		c.Status = "interrupted"
	}
	for _, t := range st.Tasks {
		if t.Status == state.TaskDone {
			c.TasksDone++
		}
	}
	if st.Gate != nil {
		c.GateKind, c.GateMessage = st.Gate.Kind, st.Gate.Message
	}
	c.Activity = activity(st)
	if c.Column == "done" && prMerged(st.Repo, st.PRURL) {
		c.Column, c.Status, c.Activity = "merged", "merged", "Merged into "+st.BaseBranch
	}
	return c
}

// prCheck caches what gh said about a pull request, so the one-second refresh never waits on the network.
type prCheck struct {
	merged, busy bool
	at           time.Time
}

var (
	prMu     sync.Mutex
	prChecks = map[string]*prCheck{}
)

const prRecheck = 2 * time.Minute

// prMerged returns the last known answer and refreshes it in the background when stale. A merge is final, so a merged PR is never asked again.
func prMerged(repo, url string) bool {
	if url == "" {
		return false
	}
	prMu.Lock()
	defer prMu.Unlock()
	c := prChecks[url]
	if c == nil {
		c = &prCheck{}
		prChecks[url] = c
	}
	if !c.merged && !c.busy && time.Since(c.at) > prRecheck {
		c.busy = true
		go func() {
			merged, err := github.PRMerged(repo, url)
			prMu.Lock()
			defer prMu.Unlock()
			c.busy, c.at = false, time.Now()
			if err == nil {
				c.merged = merged
			}
		}()
	}
	return c.merged
}

var gateLabels = map[string]string{
	state.GatePlan:        "Approve the plan",
	state.GatePrePR:       "Approve opening the PR",
	state.GateFixLimit:    "Fix limit reached",
	state.GateMergeFailed: "Merge conflict",
	state.GateBudget:      "Token budget reached",
}

// activity is a one-line human description of what is happening now.
func activity(st *state.State) string {
	switch {
	case st.Interrupted():
		return "Worker stopped unexpectedly: resume to continue"
	case st.Status == state.StatusGated && st.Gate != nil:
		if l, ok := gateLabels[st.Gate.Kind]; ok {
			return l
		}
		return "Waiting at " + st.Gate.Kind
	case st.Status == state.StatusFailed:
		return "Failed during " + st.Stage
	case st.Status == state.StatusAborted:
		return "Aborted"
	case st.Status == state.StatusDone:
		return "Pull request opened"
	}
	var running []string
	for _, role := range config.Roles {
		if rs := st.Roles[role]; rs != nil && rs.Status == state.RoleRunning {
			running = append(running, role)
		}
	}
	if len(running) > 0 {
		s := strings.Join(running, " + ") + " working"
		if st.Stage == state.StageImplement {
			var ids []string
			for id, t := range st.Tasks {
				if t.Status == state.TaskRunning {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			if len(ids) > 0 {
				s += " on " + strings.Join(ids, ", ")
			}
		}
		if st.Stage == state.StageFix {
			s += " (fix round " + itoa(st.FixIter+1) + ")"
		}
		return s
	}
	switch st.Stage {
	case state.StageTest:
		return "Running build, lint and tests"
	case state.StageDeliver:
		return "Pushing and opening the PR"
	}
	return "Starting " + st.Stage
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
