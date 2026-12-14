package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"swf/internal/config"
	"swf/internal/gitx"
	"swf/internal/registry"
	"swf/internal/state"
)

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string, n int) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > n {
		s = strings.TrimRight(s[:n], "-")
	}
	if s == "" {
		s = "run"
	}
	return s
}

// Create sets up a new run: branch, worktree and initial state.
func Create(repo string, in state.Input, sets []string) (*state.State, error) {
	cfg, err := config.Load(repo, sets)
	if err != nil {
		return nil, err
	}
	g := gitx.Git{Dir: repo}
	if _, err := g.Head(); err != nil {
		return nil, fmt.Errorf("the repository has no commits yet; commit something first")
	}
	if err := g.EnsureExcluded(".factory/runs/", ".factory/worktrees/"); err != nil {
		return nil, err
	}
	base := cfg.GitHub.BaseBranch
	if base == "" {
		base = g.DefaultBranch(orDefault(cfg.GitHub.Remote, "origin"))
	}
	// Start from the latest base; offline or no remote just means we use the local ref.
	if err := g.Pull(orDefault(cfg.GitHub.Remote, "origin"), base); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not update %s: %v\n", base, err)
	}
	baseCommit, err := g.Run("rev-parse", base)
	if err != nil {
		return nil, fmt.Errorf("base branch %q: %w", base, err)
	}
	label := in.Text
	switch in.Kind {
	case "issue":
		label = fmt.Sprintf("issue-%d", in.Issue)
	case "spec":
		label = strings.TrimSuffix(filepath.Base(in.Path), filepath.Ext(in.Path))
	}
	id := time.Now().Format("20060102-150405") + "-" + slug(label, 28)
	title := strings.TrimSpace(strings.SplitN(strings.TrimSpace(in.Text), "\n", 2)[0])
	switch {
	case in.Kind == "issue":
		title = fmt.Sprintf("Issue #%d", in.Issue)
	case len(title) > 90:
		title = title[:87] + "..."
	}
	st := &state.State{
		ID: id, Title: strings.TrimLeft(title, "# "), Repo: repo, Branch: "factory/" + id, BaseBranch: base, BaseCommit: baseCommit,
		Worktree: filepath.Join(state.WorktreesDir(repo), id),
		Input:    in, Sets: sets, Stage: state.StageIntake, Status: state.StatusRunning,
		Tasks: map[string]*state.Task{}, Created: time.Now(),
	}
	if err := g.WorktreeAdd(st.Worktree, st.Branch, baseCommit); err != nil {
		return nil, err
	}
	if err := st.Save(); err != nil {
		return nil, err
	}
	_, _ = registry.Add(repo)
	return st, nil
}

// Approve clears the current gate so the run can continue.
func Approve(st *state.State) error {
	if st.Status != state.StatusGated || st.Gate == nil {
		return fmt.Errorf("run %s is not waiting at a gate (status: %s)", st.ID, st.Status)
	}
	return st.Update(func(s *state.State) {
		if s.Gate.Kind == state.GateBudget {
			// The limit is max_tokens + BudgetExtra; this allows another max_tokens from here.
			s.BudgetExtra = s.Usage.Total()
		}
		s.Gate = nil
		s.Status = state.StatusRunning
		s.Error = ""
	})
}

// Revise re-runs the gated stage with human feedback.
func Revise(st *state.State, feedback string) error {
	if st.Status != state.StatusGated || st.Gate == nil {
		return fmt.Errorf("run %s is not waiting at a gate (status: %s)", st.ID, st.Status)
	}
	if strings.TrimSpace(feedback) == "" {
		return fmt.Errorf("revise needs feedback text")
	}
	kind := st.Gate.Kind
	if kind == state.GateBudget {
		return fmt.Errorf("the budget gate can only be approved (adds budget) or aborted")
	}
	return st.Update(func(s *state.State) {
		switch kind {
		case state.GatePlan:
			s.Feedback = feedback
			s.Stage = state.StageSpec
		case state.GatePrePR:
			s.Findings = "The human reviewer requested these changes before opening the PR:\n\n" + feedback
			s.Feedback = ""
			s.FixIter = 0
			s.Stage = state.StageFix
		case state.GateFixLimit:
			s.Feedback = feedback
			s.FixIter = 0
			s.Stage = state.StageFix
		case state.GateMergeFailed:
			for _, t := range s.Tasks {
				if t.Status != state.TaskDone {
					t.Feedback = feedback
				}
			}
		}
		s.Gate = nil
		s.Status = state.StatusRunning
		s.Error = ""
	})
}

// PrepareResume makes a failed or interrupted run runnable again.
func PrepareResume(st *state.State) error {
	switch st.Status {
	case state.StatusDone, state.StatusAborted:
		return fmt.Errorf("run %s is %s", st.ID, st.Status)
	case state.StatusGated:
		return fmt.Errorf("run %s is waiting at the %s gate: approve, revise or abort it", st.ID, st.Gate.Kind)
	case state.StatusRunning:
		if st.WorkerAlive() {
			return fmt.Errorf("run %s is already running (pid %d)", st.ID, st.PID)
		}
	}
	return st.Update(func(s *state.State) {
		s.Status = state.StatusRunning
		s.Error = ""
		for _, t := range s.Tasks {
			if t.Status == state.TaskRunning {
				t.Status = state.TaskPending
			}
		}
	})
}

// Abort stops the worker, removes the run's worktrees and marks it aborted. The branch is kept.
func Abort(st *state.State) error {
	if st.WorkerAlive() {
		_ = syscall.Kill(-st.PID, syscall.SIGTERM)
		_ = syscall.Kill(st.PID, syscall.SIGTERM)
		for i := 0; i < 50 && st.WorkerAlive(); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	g := gitx.Git{Dir: st.Repo}
	subs, _ := filepath.Glob(filepath.Join(state.WorktreesDir(st.Repo), st.ID+"--*"))
	for _, p := range subs {
		g.WorktreeRemove(p)
		g.DeleteBranch(st.Branch + "--" + strings.TrimPrefix(filepath.Base(p), st.ID+"--"))
	}
	if _, err := os.Stat(st.Worktree); err == nil {
		g.WorktreeRemove(st.Worktree)
	}
	return st.Update(func(s *state.State) {
		s.Status = state.StatusAborted
		s.Gate = nil
		s.PID = 0
	})
}
