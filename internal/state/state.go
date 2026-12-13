// Package state persists a run's progress in .factory/runs/<id>/state.json.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Stages in order. "fix" re-enters the loop fix → test → review.
const (
	StageIntake    = "intake"
	StageSpec      = "spec"
	StagePlan      = "plan"
	StageImplement = "implement"
	StageTest      = "test"
	StageReview    = "review"
	StageFix       = "fix"
	StageDocs      = "docs"
	StagePrePR     = "pre_pr"
	StageDeliver   = "deliver"
	StageDone      = "done"
)

// Run statuses.
const (
	StatusRunning = "running"
	StatusGated   = "gated"
	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusAborted = "aborted"
)

// Gate kinds.
const (
	GatePlan        = "plan"
	GatePrePR       = "pre_pr"
	GateFixLimit    = "fix_limit"
	GateMergeFailed = "merge_failed"
	GateBudget      = "budget"
)

// Task statuses.
const (
	TaskPending     = "pending"
	TaskRunning     = "running"
	TaskDone        = "done"
	TaskMergeFailed = "merge_failed"
)

type Input struct {
	Kind  string `json:"kind"` // prompt | spec | issue
	Text  string `json:"text,omitempty"`
	Path  string `json:"path,omitempty"`
	Issue int    `json:"issue,omitempty"`
}

type Gate struct {
	Kind      string   `json:"kind"`
	Message   string   `json:"message"`
	Artifacts []string `json:"artifacts,omitempty"`
}

type Task struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Sequential bool   `json:"sequential,omitempty"` // forced to run alone (after a failed merge)
	Feedback   string `json:"feedback,omitempty"`
}

// Role statuses.
const (
	RoleRunning = "running"
	RoleDone    = "done"
	RoleFailed  = "failed"
)

// RoleState tracks a role's agent calls for status displays.
type RoleState struct {
	Status   string    `json:"status"`
	Agent    string    `json:"agent"`
	Model    string    `json:"model,omitempty"`
	Effort   string    `json:"effort,omitempty"`
	Calls    int       `json:"calls"`
	Running  int       `json:"running,omitempty"` // calls in flight (parallel tasks)
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"`
	LastLog  string    `json:"last_log,omitempty"`
	Error    string    `json:"error,omitempty"`
}

type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	// Calls whose agent reported no usage.
	UnknownCalls int `json:"unknown_calls"`
}

func (u Usage) Total() int { return u.InputTokens + u.OutputTokens }

type State struct {
	ID           string                `json:"id"`
	Repo         string                `json:"repo"`
	Branch       string                `json:"branch"`
	BaseBranch   string                `json:"base_branch"`
	BaseCommit   string                `json:"base_commit"`
	Worktree     string                `json:"worktree"`
	Title        string                `json:"title,omitempty"`
	Input        Input                 `json:"input"`
	Sets         []string              `json:"sets,omitempty"`
	Stage        string                `json:"stage"`
	Status       string                `json:"status"`
	Gate         *Gate                 `json:"gate,omitempty"`
	Feedback     string                `json:"feedback,omitempty"`
	Findings     string                `json:"findings,omitempty"` // pending findings for the fix stage
	FixIter      int                   `json:"fix_iteration"`
	TestsWritten bool                  `json:"tests_written,omitempty"`
	Tasks        map[string]*Task      `json:"tasks,omitempty"`
	Roles        map[string]*RoleState `json:"roles,omitempty"`
	Usage        Usage                 `json:"usage"`
	BudgetExtra  int                   `json:"budget_extra,omitempty"`
	LogSeq       int                   `json:"log_seq"`
	PID          int                   `json:"pid,omitempty"`
	Error        string                `json:"error,omitempty"`
	PRURL        string                `json:"pr_url,omitempty"`
	Created      time.Time             `json:"created"`
	Updated      time.Time             `json:"updated"`

	mu sync.Mutex `json:"-"`
}

// Dir layout helpers.
func FactoryDir(repo string) string   { return filepath.Join(repo, ".factory") }
func RunsDir(repo string) string      { return filepath.Join(repo, ".factory", "runs") }
func WorktreesDir(repo string) string { return filepath.Join(repo, ".factory", "worktrees") }
func RunDir(repo, id string) string   { return filepath.Join(RunsDir(repo), id) }

func (s *State) Dir() string             { return RunDir(s.Repo, s.ID) }
func (s *State) Path(name string) string { return filepath.Join(s.Dir(), name) }
func (s *State) LogsDir() string         { return filepath.Join(s.Dir(), "logs") }

// Lock/Unlock guard concurrent mutation from parallel tasks.
func (s *State) Lock()   { s.mu.Lock() }
func (s *State) Unlock() { s.mu.Unlock() }

// Save writes state.json atomically. Caller must not hold the lock.
func (s *State) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *State) saveLocked() error {
	s.Updated = time.Now()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir(), 0o755); err != nil {
		return err
	}
	tmp := s.Path("state.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path("state.json"))
}

// Update applies fn under the lock and saves.
func (s *State) Update(fn func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
	return s.saveLocked()
}

// NextLog reserves a log file path.
func (s *State) NextLog(name string) string {
	s.mu.Lock()
	s.LogSeq++
	n := s.LogSeq
	s.mu.Unlock()
	_ = os.MkdirAll(s.LogsDir(), 0o755)
	return filepath.Join(s.LogsDir(), fmt.Sprintf("%03d-%s.log", n, name))
}

// WriteArtifact writes a file into the run directory.
func (s *State) WriteArtifact(name, content string) error {
	if err := os.MkdirAll(s.Dir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.Path(name), []byte(content), 0o644)
}

// ReadArtifact returns the content of a run artifact, or "" if missing.
func (s *State) ReadArtifact(name string) string {
	b, _ := os.ReadFile(s.Path(name))
	return string(b)
}

func Load(repo, id string) (*State, error) {
	b, err := os.ReadFile(filepath.Join(RunDir(repo, id), "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("run %q not found", id)
		}
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("run %s: corrupt state.json: %w", id, err)
	}
	if s.Tasks == nil {
		s.Tasks = map[string]*Task{}
	}
	return &s, nil
}

// List returns all runs, newest first.
func List(repo string) ([]*State, error) {
	entries, err := os.ReadDir(RunsDir(repo))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*State
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		s, err := Load(repo, e.Name())
		if err == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// Resolve finds a run by exact id, unique prefix, or "" for the latest.
func Resolve(repo, id string) (*State, error) {
	all, err := List(repo)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, errors.New("no factory runs in this repository")
	}
	if id == "" {
		return all[0], nil
	}
	var match []*State
	for _, s := range all {
		if s.ID == id {
			return s, nil
		}
		if strings.HasPrefix(s.ID, id) {
			match = append(match, s)
		}
	}
	switch len(match) {
	case 0:
		return nil, fmt.Errorf("run %q not found", id)
	case 1:
		return match[0], nil
	default:
		return nil, fmt.Errorf("run id %q is ambiguous", id)
	}
}

// WorkerAlive reports whether the recorded worker process still exists.
func (s *State) WorkerAlive() bool {
	if s.PID <= 0 {
		return false
	}
	p, err := os.FindProcess(s.PID)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

// Interrupted reports a run that claims to be running but has no live worker
// (crash, reboot). Brief gaps while a worker starts are tolerated.
func (s *State) Interrupted() bool {
	if s.Status != StatusRunning || s.WorkerAlive() {
		return false
	}
	return time.Since(s.Updated) > 15*time.Second
}
