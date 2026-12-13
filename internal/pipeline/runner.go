// Package pipeline runs the factory's stages and gates for one run.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"swf/internal/agent"
	"swf/internal/config"
	"swf/internal/detect"
	"swf/internal/gitx"
	"swf/internal/prompts"
	"swf/internal/state"
)

// GateError stops the run until a human approves, revises or aborts.
type GateError struct {
	Kind      string
	Message   string
	Artifacts []string
}

func (g *GateError) Error() string { return "gate " + g.Kind + ": " + g.Message }

type Runner struct {
	St   *state.State
	Cfg  *config.Config
	Cmds config.Commands
	Out  io.Writer // progress log
}

func NewRunner(st *state.State, out io.Writer) (*Runner, error) {
	cfg, err := config.Load(st.Repo, st.Sets)
	if err != nil {
		return nil, err
	}
	return &Runner{St: st, Cfg: cfg, Cmds: detect.Commands(st.Worktree, cfg.Commands), Out: out}, nil
}

func (r *Runner) logf(format string, a ...any) {
	fmt.Fprintf(r.Out, "[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

func (r *Runner) git() gitx.Git { return gitx.Git{Dir: r.St.Worktree} }

// Run advances the pipeline until it finishes, fails, or reaches a gate.
func (r *Runner) Run(ctx context.Context) error {
	st := r.St
	for st.Status == state.StatusRunning && st.Stage != state.StageDone {
		r.logf("stage: %s", st.Stage)
		var err error
		switch st.Stage {
		case state.StageIntake:
			err = r.intake()
		case state.StageSpec:
			err = r.spec(ctx)
		case state.StagePlan:
			err = r.plan(ctx)
		case state.StageImplement:
			err = r.implement(ctx)
		case state.StageTest:
			err = r.test(ctx)
		case state.StageReview:
			err = r.review(ctx)
		case state.StageFix:
			err = r.fix(ctx)
		case state.StageDocs:
			err = r.docs(ctx)
		case state.StagePrePR:
			err = r.prePR()
		case state.StageDeliver:
			err = r.deliver()
		default:
			err = fmt.Errorf("unknown stage %q", st.Stage)
		}
		var gate *GateError
		switch {
		case errors.As(err, &gate):
			r.logf("paused at gate %s: %s", gate.Kind, gate.Message)
			return st.Update(func(s *state.State) {
				s.Status = state.StatusGated
				s.Gate = &state.Gate{Kind: gate.Kind, Message: gate.Message, Artifacts: gate.Artifacts}
				s.PID = 0
			})
		case ctx.Err() != nil:
			return st.Update(func(s *state.State) { s.PID = 0 })
		case err != nil:
			r.logf("failed in %s: %v", st.Stage, err)
			_ = st.Update(func(s *state.State) {
				s.Status = state.StatusFailed
				s.Error = fmt.Sprintf("%s: %v", s.Stage, err)
				s.PID = 0
			})
			return err
		}
	}
	if st.Stage == state.StageDone {
		r.logf("run finished: %s", st.PRURL)
		return st.Update(func(s *state.State) { s.Status = state.StatusDone; s.PID = 0 })
	}
	return nil
}

func (r *Runner) advance(stage string) error {
	return r.St.Update(func(s *state.State) { s.Stage = stage })
}

// ---- budget ----

func (r *Runner) checkBudget() error {
	max := r.Cfg.Budget.MaxTokens
	if max <= 0 {
		return nil
	}
	limit := max + r.St.BudgetExtra
	if used := r.St.Usage.Total(); used >= limit {
		return &GateError{Kind: state.GateBudget,
			Message: fmt.Sprintf("token budget reached: %d of %d tokens used. Approve to allow another %d tokens, or abort.", used, limit, max)}
	}
	return nil
}

// ---- agent calls ----

type call struct {
	role     string
	workdir  string
	prompt   string
	readOnly bool
	logName  string
}

func (r *Runner) callAgent(ctx context.Context, c call) (string, error) {
	if err := r.checkBudget(); err != nil {
		return "", err
	}
	rc := r.Cfg.Roles[c.role]
	ac := r.Cfg.Agents[rc.Agent]
	a, err := agent.New(rc.Agent, ac)
	if err != nil {
		return "", err
	}
	tmp := r.St.Path("tmp")
	_ = os.MkdirAll(tmp, 0o755)
	name := c.logName
	if name == "" {
		name = c.role
	}
	logPath := r.St.NextLog(name)
	r.logf("%s → %s/%s effort=%s (log: %s)", name, rc.Agent, orDefault(rc.Model, "default"), orDefault(rc.Effort, "default"), filepath.Base(logPath))
	start := time.Now()
	_ = r.St.Update(func(s *state.State) {
		if s.Roles == nil {
			s.Roles = map[string]*state.RoleState{}
		}
		rs := s.Roles[c.role]
		if rs == nil {
			rs = &state.RoleState{}
			s.Roles[c.role] = rs
		}
		if rs.Running == 0 {
			rs.Started = start
		}
		rs.Status, rs.Agent, rs.Model, rs.Effort, rs.Error = state.RoleRunning, rc.Agent, rc.Model, rc.Effort, ""
		rs.Running++
		rs.Calls++
		rs.LastLog = filepath.Base(logPath)
	})
	res, err := a.Run(ctx, agent.Request{
		Role: c.role, Model: rc.Model, Effort: rc.Effort, WorkDir: c.workdir, Prompt: c.prompt,
		ReadOnly: c.readOnly, TmpDir: tmp, LogPath: logPath, RunID: r.St.ID,
	})
	_ = r.St.Update(func(s *state.State) {
		rs := s.Roles[c.role]
		rs.Running--
		switch {
		case err != nil:
			rs.Status, rs.Error = state.RoleFailed, err.Error()
		case rs.Running == 0:
			rs.Status = state.RoleDone
		}
		if rs.Running == 0 {
			rs.Finished = time.Now()
		}
	})
	if err != nil {
		return "", fmt.Errorf("%s (%s): %w", name, rc.Agent, err)
	}
	_ = r.St.Update(func(s *state.State) {
		if res.Usage == nil {
			s.Usage.UnknownCalls++
		} else {
			s.Usage.InputTokens += res.Usage.InputTokens
			s.Usage.OutputTokens += res.Usage.OutputTokens
		}
	})
	r.logf("%s done in %s (tokens used so far: %d)", name, time.Since(start).Round(time.Second), r.St.Usage.Total())
	return res.Output, nil
}

func (r *Runner) prompt(role string) (*prompts.Builder, error) {
	base, err := prompts.Role(r.St.Repo, role)
	if err != nil {
		return nil, err
	}
	return prompts.New(base), nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func (r *Runner) commandsSummary() string {
	var b strings.Builder
	for _, kv := range [][2]string{{"build", r.Cmds.Build}, {"lint", r.Cmds.Lint}, {"test", r.Cmds.Test}} {
		if kv[1] != "" {
			fmt.Fprintf(&b, "- %s: `%s`\n", kv[0], kv[1])
		}
	}
	if b.Len() == 0 {
		return "No build/test commands are configured or detected."
	}
	return b.String()
}
