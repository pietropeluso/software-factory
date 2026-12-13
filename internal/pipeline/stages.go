package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"

	"swf/internal/github"
	"swf/internal/gitx"
	"swf/internal/state"
)

const maxDiffBytes = 200_000

// ---- intake ----

func (r *Runner) intake() error {
	in := r.St.Input
	var req string
	switch in.Kind {
	case "issue":
		md, err := github.IssueMarkdown(r.St.Repo, in.Issue)
		if err != nil {
			return err
		}
		req = md
		if first := strings.SplitN(md, "\n", 2)[0]; strings.HasPrefix(first, "# ") {
			_ = r.St.Update(func(s *state.State) { s.Title = strings.TrimPrefix(first, "# ") })
		}
	case "spec":
		req = "# Specification provided by the user (" + in.Path + ")\n\n" + in.Text
	default:
		req = "# Request\n\n" + in.Text
	}
	if err := r.St.WriteArtifact("request.md", req); err != nil {
		return err
	}
	return r.advance(state.StageSpec)
}

// ---- spec ----

func (r *Runner) spec(ctx context.Context) error {
	p, err := r.prompt("spec")
	if err != nil {
		return err
	}
	p.Section("Request", r.St.ReadArtifact("request.md"))
	if r.St.Feedback != "" {
		p.Section("Previous specification", r.St.ReadArtifact("spec.md"))
		p.Section("Human feedback to address (takes priority)", r.St.Feedback)
	}
	out, err := r.callAgent(ctx, call{role: "spec", workdir: r.St.Worktree, prompt: p.String(), readOnly: true})
	if err != nil {
		return err
	}
	if err := r.St.WriteArtifact("spec.md", strings.TrimSpace(out)+"\n"); err != nil {
		return err
	}
	return r.advance(state.StagePlan)
}

// ---- plan ----

func (r *Runner) plan(ctx context.Context) error {
	p, err := r.prompt("planner")
	if err != nil {
		return err
	}
	p.Section("Specification", r.St.ReadArtifact("spec.md"))
	if r.St.Feedback != "" {
		p.Section("Previous plan", r.St.ReadArtifact("plan.md"))
		p.Section("Human feedback to address (takes priority)", r.St.Feedback)
	}
	base := p.String()
	prompt := base
	var plan *Plan
	var out string
	for attempt := 1; ; attempt++ {
		out, err = r.callAgent(ctx, call{role: "planner", workdir: r.St.Worktree, prompt: prompt, readOnly: true})
		if err != nil {
			return err
		}
		plan, err = ParsePlan(out)
		if err == nil {
			break
		}
		if attempt == 2 {
			return fmt.Errorf("planner produced an invalid plan twice: %w", err)
		}
		r.logf("plan invalid (%v); asking the planner again", err)
		prompt = base + "\n\n---\n\n## Your previous reply was rejected\n\n" + err.Error() +
			"\n\nReply again with the full plan, ending with a valid ```json block as specified.\n\nPrevious reply:\n\n" + out
	}
	pj, _ := json.MarshalIndent(plan, "", "  ")
	if err := r.St.WriteArtifact("plan.md", strings.TrimSpace(out)+"\n"); err != nil {
		return err
	}
	if err := r.St.WriteArtifact("plan.json", string(pj)+"\n"); err != nil {
		return err
	}
	if err := r.St.Update(func(s *state.State) {
		s.Feedback = ""
		s.Title = plan.Title
		s.Tasks = map[string]*state.Task{}
		for _, t := range plan.Tasks {
			s.Tasks[t.ID] = &state.Task{ID: t.ID, Status: state.TaskPending}
		}
		s.Stage = state.StageImplement
	}); err != nil {
		return err
	}
	if r.Cfg.HasGate(state.GatePlan) {
		return &GateError{Kind: state.GatePlan,
			Message:   fmt.Sprintf("Spec and plan ready (%d task(s)): %q. Approve to start implementation, or revise with feedback.", len(plan.Tasks), plan.Title),
			Artifacts: []string{r.St.Path("spec.md"), r.St.Path("plan.md")}}
	}
	return nil
}

func (r *Runner) loadPlan() (*Plan, error) {
	var p Plan
	if err := json.Unmarshal([]byte(r.St.ReadArtifact("plan.json")), &p); err != nil {
		return nil, fmt.Errorf("plan.json: %w", err)
	}
	return &p, nil
}

// ---- implement ----

func (r *Runner) implement(ctx context.Context) error {
	plan, err := r.loadPlan()
	if err != nil {
		return err
	}
	for {
		batch, err := r.nextBatch(plan)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return r.advance(state.StageTest)
		}
		if err := r.checkBudget(); err != nil {
			return err
		}
		if len(batch) == 1 {
			if err := r.runTaskInPlace(ctx, plan, batch[0]); err != nil {
				return err
			}
			continue
		}
		if err := r.runParallel(ctx, plan, batch); err != nil {
			return err
		}
	}
}

// nextBatch picks ready tasks that can run together (disjoint files, capped).
func (r *Runner) nextBatch(plan *Plan) ([]*PlanTask, error) {
	var ready []*PlanTask
	pending := 0
	for i := range plan.Tasks {
		t := &plan.Tasks[i]
		ts := r.St.Tasks[t.ID]
		if ts == nil || ts.Status == state.TaskDone {
			continue
		}
		pending++
		ok := true
		for _, d := range t.DependsOn {
			if dt := r.St.Tasks[d]; dt == nil || dt.Status != state.TaskDone {
				ok = false
			}
		}
		if ok {
			ready = append(ready, t)
		}
	}
	if pending == 0 {
		return nil, nil
	}
	if len(ready) == 0 {
		return nil, fmt.Errorf("no runnable tasks: dependencies cannot be satisfied")
	}
	for _, t := range ready {
		if r.St.Tasks[t.ID].Sequential || len(t.Files) == 0 {
			return []*PlanTask{t}, nil
		}
	}
	var batch []*PlanTask
	for _, t := range ready {
		if len(batch) >= r.Cfg.Pipeline.MaxParallelTasks {
			break
		}
		clash := false
		for _, b := range batch {
			if filesOverlap(t.Files, b.Files) {
				clash = true
			}
		}
		if !clash {
			batch = append(batch, t)
		}
	}
	return batch, nil
}

func (r *Runner) taskPrompt(t *PlanTask) (string, error) {
	p, err := r.prompt("implementer")
	if err != nil {
		return "", err
	}
	p.Section("Specification", r.St.ReadArtifact("spec.md"))
	p.Section("Overall plan (other tasks may be done by other engineers)", r.St.ReadArtifact("plan.md"))
	task := fmt.Sprintf("**%s: %s**\n\n%s\n\nFiles expected to change: %s",
		t.ID, t.Title, t.Description, strings.Join(t.Files, ", "))
	p.Section("Your task", task)
	p.Section("Build and test commands", r.commandsSummary())
	if ts := r.St.Tasks[t.ID]; ts != nil && ts.Feedback != "" {
		p.Section("Human feedback for this task", ts.Feedback)
	}
	return p.String(), nil
}

func (r *Runner) setTask(id, status string) error {
	return r.St.Update(func(s *state.State) {
		if t := s.Tasks[id]; t != nil {
			t.Status = status
		}
	})
}

func (r *Runner) runTaskInPlace(ctx context.Context, plan *Plan, t *PlanTask) error {
	prompt, err := r.taskPrompt(t)
	if err != nil {
		return err
	}
	if err := r.setTask(t.ID, state.TaskRunning); err != nil {
		return err
	}
	if _, err := r.callAgent(ctx, call{role: "implementer", workdir: r.St.Worktree, prompt: prompt, logName: "implementer-" + t.ID}); err != nil {
		return err
	}
	if _, err := r.git().CommitAll(fmt.Sprintf("factory: %s (%s)", t.Title, t.ID)); err != nil {
		return err
	}
	return r.setTask(t.ID, state.TaskDone)
}

func (r *Runner) subWorktree(id string) (path, branch string) {
	return state.WorktreesDir(r.St.Repo) + "/" + r.St.ID + "--" + id, r.St.Branch + "--" + id
}

func (r *Runner) runParallel(ctx context.Context, plan *Plan, batch []*PlanTask) error {
	ids := make([]string, len(batch))
	for i, t := range batch {
		ids[i] = t.ID
	}
	r.logf("running %d tasks in parallel: %s", len(batch), strings.Join(ids, ", "))
	head, err := r.git().Head()
	if err != nil {
		return err
	}
	repo := gitx.Git{Dir: r.St.Repo}
	cleanup := func() {
		for _, t := range batch {
			path, branch := r.subWorktree(t.ID)
			repo.WorktreeRemove(path)
			repo.DeleteBranch(branch)
		}
	}
	defer cleanup()
	cleanup() // leftovers from an interrupted attempt

	errs := make([]error, len(batch))
	var wg sync.WaitGroup
	for i, t := range batch {
		path, branch := r.subWorktree(t.ID)
		if err := repo.WorktreeAdd(path, branch, head); err != nil {
			return err
		}
		prompt, err := r.taskPrompt(t)
		if err != nil {
			return err
		}
		_ = r.setTask(t.ID, state.TaskRunning)
		wg.Add(1)
		go func(i int, t *PlanTask, path, prompt string) {
			defer wg.Done()
			if _, err := r.callAgent(ctx, call{role: "implementer", workdir: path, prompt: prompt, logName: "implementer-" + t.ID}); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = gitx.Git{Dir: path}.CommitAll(fmt.Sprintf("factory: %s (%s)", t.Title, t.ID))
		}(i, t, path, prompt)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			_ = r.setTask(batch[i].ID, state.TaskPending)
			return err // GateError (budget) or failure; finished siblings are redone on resume
		}
	}
	// Merge each task branch into the run branch.
	g := r.git()
	for _, t := range batch {
		_, branch := r.subWorktree(t.ID)
		conflict, err := g.Merge(branch, fmt.Sprintf("factory: merge %s (%s)", t.Title, t.ID))
		if err != nil {
			return err
		}
		if conflict {
			if err := r.resolveConflict(ctx, t); err != nil {
				g.MergeAbort()
				// Mark every unmerged task of this batch to be redone one by one.
				_ = r.St.Update(func(s *state.State) {
					for _, bt := range batch {
						if s.Tasks[bt.ID].Status != state.TaskDone {
							s.Tasks[bt.ID].Status = state.TaskPending
							s.Tasks[bt.ID].Sequential = true
						}
					}
				})
				var gate *GateError
				if asGate(err, &gate) {
					return err
				}
				return &GateError{Kind: state.GateMergeFailed,
					Message: fmt.Sprintf("Task %s conflicted with parallel work and the implementer could not resolve it (%v). Approve to redo the remaining tasks one at a time, revise to add guidance, or abort.", t.ID, err)}
			}
		}
		if err := r.setTask(t.ID, state.TaskDone); err != nil {
			return err
		}
	}
	return nil
}

func asGate(err error, g **GateError) bool {
	ge, ok := err.(*GateError)
	if ok {
		*g = ge
	}
	return ok
}

func (r *Runner) resolveConflict(ctx context.Context, t *PlanTask) error {
	g := r.git()
	files, _ := g.ConflictedFiles()
	r.logf("merge conflict for %s in %s; asking the implementer to resolve", t.ID, strings.Join(files, ", "))
	p, err := r.prompt("implementer")
	if err != nil {
		return err
	}
	p.Section("Specification", r.St.ReadArtifact("spec.md"))
	p.Section("Overall plan", r.St.ReadArtifact("plan.md"))
	p.Section("Your task: resolve a merge conflict",
		fmt.Sprintf("Task %s (%s) was implemented in parallel with other tasks and merging it conflicted.\n"+
			"Resolve the conflict markers (<<<<<<<, =======, >>>>>>>) in these files so that BOTH sides' "+
			"intent is preserved and the code builds:\n\n- %s\n\nDo not run git commands.", t.ID, t.Title, strings.Join(files, "\n- ")))
	if _, err := r.callAgent(ctx, call{role: "implementer", workdir: r.St.Worktree, prompt: p.String(), logName: "merge-" + t.ID}); err != nil {
		return err
	}
	for _, f := range files {
		b, _ := os.ReadFile(r.St.Worktree + "/" + f)
		if bytes.Contains(b, []byte("<<<<<<<")) || bytes.Contains(b, []byte(">>>>>>>")) {
			return fmt.Errorf("conflict markers remain in %s", f)
		}
	}
	if _, err := g.CommitAll(fmt.Sprintf("factory: merge %s (%s), conflicts resolved", t.Title, t.ID)); err != nil {
		return err
	}
	return nil
}

// ---- test ----

type checkResult struct {
	Name, Cmd, Output string
	OK                bool
}

func (r *Runner) test(ctx context.Context) error {
	if !r.St.TestsWritten {
		p, err := r.prompt("tester")
		if err != nil {
			return err
		}
		p.Section("Specification", r.St.ReadArtifact("spec.md"))
		p.Section("Plan", r.St.ReadArtifact("plan.md"))
		p.Section("Changes so far", r.git().Diff(r.St.BaseCommit, maxDiffBytes/2))
		p.Section("Build and test commands", r.commandsSummary())
		if _, err := r.callAgent(ctx, call{role: "tester", workdir: r.St.Worktree, prompt: p.String()}); err != nil {
			return err
		}
		if _, err := r.git().CommitAll("factory: tests"); err != nil {
			return err
		}
		if err := r.St.Update(func(s *state.State) { s.TestsWritten = true }); err != nil {
			return err
		}
	}
	results := r.runChecks(ctx)
	var log strings.Builder
	var failed []checkResult
	for _, c := range results {
		status := "PASS"
		if !c.OK {
			status = "FAIL"
			failed = append(failed, c)
		}
		fmt.Fprintf(&log, "=== %s: %s (%s)\n%s\n\n", status, c.Name, c.Cmd, c.Output)
		r.logf("check %s: %s", c.Name, status)
	}
	if err := r.St.WriteArtifact("tests.log", log.String()); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(failed) == 0 {
		return r.advance(state.StageReview)
	}
	var f strings.Builder
	f.WriteString("These checks failed. Fix the implementation (or the tests, only if the test itself is wrong):\n\n")
	for _, c := range failed {
		fmt.Fprintf(&f, "### %s: `%s`\n```\n%s\n```\n", c.Name, c.Cmd, tailStr(c.Output, 6000))
	}
	return r.toFix(f.String(), state.StageReview, "checks are still failing")
}

func (r *Runner) runChecks(ctx context.Context) []checkResult {
	var out []checkResult
	for _, kv := range [][2]string{{"build", r.Cmds.Build}, {"lint", r.Cmds.Lint}, {"test", r.Cmds.Test}} {
		if kv[1] == "" {
			continue
		}
		cmd := exec.CommandContext(ctx, "sh", "-c", kv[1])
		cmd.Dir = r.St.Worktree
		b, err := cmd.CombinedOutput()
		out = append(out, checkResult{Name: kv[0], Cmd: kv[1], Output: string(b), OK: err == nil})
	}
	return out
}

// toFix routes findings into the fix loop, or opens the fix_limit gate.
// onApprove is the stage to continue with if the human accepts the remaining issues.
func (r *Runner) toFix(findings, onApprove, what string) error {
	if r.St.FixIter < r.Cfg.Pipeline.MaxFixIterations {
		return r.St.Update(func(s *state.State) {
			s.Findings = findings
			s.Stage = state.StageFix
		})
	}
	if err := r.St.Update(func(s *state.State) {
		s.Findings = findings
		s.Stage = onApprove
	}); err != nil {
		return err
	}
	if err := r.St.WriteArtifact("open-findings.md", findings); err != nil {
		return err
	}
	return &GateError{Kind: state.GateFixLimit,
		Message:   fmt.Sprintf("After %d automatic fix attempt(s), %s. Approve to continue anyway, revise with guidance (restarts the fix loop), or abort.", r.St.FixIter, what),
		Artifacts: []string{r.St.Path("open-findings.md")}}
}

// ---- review ----

func (r *Runner) review(ctx context.Context) error {
	diff := r.git().Diff(r.St.BaseCommit, maxDiffBytes)
	roles := []string{"reviewer"}
	if rc := r.Cfg.Roles["security"]; rc.IsEnabled() {
		roles = append(roles, "security")
	}
	if err := r.checkBudget(); err != nil {
		return err
	}
	type res struct {
		out string
		err error
	}
	results := make([]res, len(roles))
	var wg sync.WaitGroup
	for i, role := range roles {
		p, err := r.prompt(role)
		if err != nil {
			return err
		}
		p.Section("Specification", r.St.ReadArtifact("spec.md"))
		if role == "reviewer" {
			p.Section("Plan", r.St.ReadArtifact("plan.md"))
			p.Section("Test results", tailStr(r.St.ReadArtifact("tests.log"), 8000))
		}
		p.Section("Diff to review", diff)
		wg.Add(1)
		go func(i int, role, prompt string) {
			defer wg.Done()
			out, err := r.callAgent(ctx, call{role: role, workdir: r.St.Worktree, prompt: prompt, readOnly: true})
			results[i] = res{out, err}
		}(i, role, p.String())
	}
	wg.Wait()
	var all []Finding
	for i, role := range roles {
		if results[i].err != nil {
			return results[i].err
		}
		out := results[i].out
		fs, ok := ParseFindings(out, role)
		if !ok {
			// Unparseable review: keep the text, treat as a blocking finding so it is not silently dropped.
			fs = []Finding{{Severity: "blocking", Title: "Review output had no findings JSON", Detail: tailStr(out, 3000), Source: role}}
		}
		all = append(all, fs...)
		name := "review.md"
		if role == "security" {
			name = "security.md"
		}
		if err := r.St.WriteArtifact(name, out); err != nil {
			return err
		}
	}
	var blocking, minor []Finding
	for _, f := range all {
		if f.Blocking() {
			blocking = append(blocking, f)
		} else {
			minor = append(minor, f)
		}
	}
	_ = r.St.WriteArtifact("minor-findings.md", FormatFindings(minor))
	r.logf("review: %d blocking, %d minor finding(s)", len(blocking), len(minor))
	if len(blocking) == 0 {
		return r.advance(state.StageDocs)
	}
	return r.toFix("Reviewers reported these blocking issues. Fix every one of them:\n\n"+FormatFindings(blocking),
		state.StageDocs, fmt.Sprintf("%d blocking review finding(s) remain", len(blocking)))
}

// ---- fix ----

func (r *Runner) fix(ctx context.Context) error {
	p, err := r.prompt("implementer")
	if err != nil {
		return err
	}
	p.Section("Specification", r.St.ReadArtifact("spec.md"))
	p.Section("Plan", r.St.ReadArtifact("plan.md"))
	p.Section("Your task: fix these problems", r.St.Findings)
	if r.St.Feedback != "" {
		p.Section("Human guidance (takes priority)", r.St.Feedback)
	}
	p.Section("Build and test commands", r.commandsSummary())
	if _, err := r.callAgent(ctx, call{role: "implementer", workdir: r.St.Worktree, prompt: p.String(),
		logName: fmt.Sprintf("fix-%d", r.St.FixIter+1)}); err != nil {
		return err
	}
	if _, err := r.git().CommitAll(fmt.Sprintf("factory: fix review/test findings (round %d)", r.St.FixIter+1)); err != nil {
		return err
	}
	return r.St.Update(func(s *state.State) {
		s.FixIter++
		s.Findings = ""
		s.Feedback = ""
		s.Stage = state.StageTest
	})
}

// ---- docs ----

func (r *Runner) docs(ctx context.Context) error {
	if rc := r.Cfg.Roles["docs"]; rc.IsEnabled() {
		p, err := r.prompt("docs")
		if err != nil {
			return err
		}
		p.Section("Specification", r.St.ReadArtifact("spec.md"))
		p.Section("Change (diff)", r.git().Diff(r.St.BaseCommit, maxDiffBytes/2))
		if _, err := r.callAgent(ctx, call{role: "docs", workdir: r.St.Worktree, prompt: p.String()}); err != nil {
			return err
		}
		if _, err := r.git().CommitAll("factory: update documentation"); err != nil {
			return err
		}
	}
	return r.advance(state.StagePrePR)
}

// ---- pre-PR gate ----

func (r *Runner) prePR() error {
	body, err := r.prBody()
	if err != nil {
		return err
	}
	if err := r.St.WriteArtifact("pr-body.md", body); err != nil {
		return err
	}
	if err := r.advance(state.StageDeliver); err != nil {
		return err
	}
	if r.Cfg.HasGate(state.GatePrePR) {
		plan, _ := r.loadPlan()
		title := ""
		if plan != nil {
			title = plan.Title
		}
		stat, _ := r.git().Run("diff", "--shortstat", r.St.BaseCommit)
		return &GateError{Kind: state.GatePrePR,
			Message:   fmt.Sprintf("Ready to push %s and open PR %q (%s). Approve to open the PR, or revise with changes you want.", r.St.Branch, title, strings.TrimSpace(stat)),
			Artifacts: []string{r.St.Path("pr-body.md"), r.St.Worktree}}
	}
	return nil
}

func (r *Runner) prBody() (string, error) {
	plan, err := r.loadPlan()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Generated by the software factory (run `%s`).\n\n", r.St.ID))
	if r.St.Input.Kind == "issue" {
		fmt.Fprintf(&b, "Closes #%d\n\n", r.St.Input.Issue)
	}
	b.WriteString("## Specification\n\n<details><summary>spec.md</summary>\n\n")
	b.WriteString(tailStr(r.St.ReadArtifact("spec.md"), 20000))
	b.WriteString("\n</details>\n\n## Plan\n\n")
	for _, t := range plan.Tasks {
		fmt.Fprintf(&b, "- **%s** %s\n", t.ID, t.Title)
	}
	b.WriteString("\n## Checks\n\n")
	for _, line := range strings.Split(r.St.ReadArtifact("tests.log"), "\n") {
		if strings.HasPrefix(line, "=== ") {
			fmt.Fprintf(&b, "- %s\n", strings.TrimPrefix(line, "=== "))
		}
	}
	if r.St.Findings != "" {
		b.WriteString("\n## Unresolved findings (accepted at the fix-limit gate)\n\n")
		b.WriteString(tailStr(r.St.Findings, 8000) + "\n")
	}
	if minor := strings.TrimSpace(r.St.ReadArtifact("minor-findings.md")); minor != "" {
		b.WriteString("\n## Non-blocking review notes\n\n" + tailStr(minor, 8000) + "\n")
	}
	roles := make([]string, 0, len(r.Cfg.Roles))
	for role, rc := range r.Cfg.Roles {
		if rc.IsEnabled() {
			roles = append(roles, fmt.Sprintf("%s=%s/%s@%s", role, rc.Agent, orDefault(rc.Model, "default"), orDefault(rc.Effort, "default")))
		}
	}
	sort.Strings(roles)
	fmt.Fprintf(&b, "\n---\nAgents: %s  \nTokens: %d in / %d out", strings.Join(roles, ", "), r.St.Usage.InputTokens, r.St.Usage.OutputTokens)
	if r.St.Usage.UnknownCalls > 0 {
		fmt.Fprintf(&b, " (+%d call(s) with unreported usage)", r.St.Usage.UnknownCalls)
	}
	b.WriteString("  \nFix rounds: " + fmt.Sprint(r.St.FixIter) + "\n")
	s := b.String()
	if len(s) > 60000 {
		s = s[:60000] + "\n\n[truncated]"
	}
	return s, nil
}

// ---- deliver ----

func (r *Runner) deliver() error {
	plan, err := r.loadPlan()
	if err != nil {
		return err
	}
	remote := orDefault(r.Cfg.GitHub.Remote, "origin")
	g := r.git()
	if !g.HasRemote(remote) {
		return fmt.Errorf("git remote %q not found; add it, then run \"factory resume %s\"", remote, r.St.ID)
	}
	r.logf("pushing %s to %s", r.St.Branch, remote)
	if err := g.Push(remote, r.St.Branch); err != nil {
		return err
	}
	url, err := github.CreatePR(r.St.Worktree, r.St.BaseBranch, r.St.Branch, plan.Title, r.St.Path("pr-body.md"), r.Cfg.GitHub.DraftPR)
	if err != nil {
		return err
	}
	if err := r.St.Update(func(s *state.State) {
		s.PRURL = url
		s.Stage = state.StageDone
	}); err != nil {
		return err
	}
	// The branch now lives on the remote; the local worktree is no longer needed.
	gitx.Git{Dir: r.St.Repo}.WorktreeRemove(r.St.Worktree)
	return nil
}

func tailStr(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}
