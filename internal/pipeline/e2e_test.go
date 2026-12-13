package pipeline

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"swf/internal/gitx"
	"swf/internal/state"
)

const fakeConfig = `
agents:
  fake:
    type: cli
    agentic: true
    cmd: ["sh", "%s"]
roles:
  spec:        { agent: fake, model: fake-model-1 }
  planner:     { agent: fake, model: fake-model-1 }
  implementer: { agent: fake, model: fake-model-1 }
  tester:      { agent: fake, model: fake-model-1 }
  reviewer:    { agent: fake, model: fake-model-1 }
  security:    { agent: fake, model: fake-model-1 }
  docs:        { agent: fake, model: fake-model-1 }
pipeline:
  gates: [plan, pre_pr]
  max_fix_iterations: 3
  max_parallel_tasks: 3
commands:
  lint: "gofmt -l . | (! grep .)"
`

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// setupRepo creates a Go repo with a bare "origin" and the fake agent configured.
func setupRepo(t *testing.T, mode string) (repo, fakeState string) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	root := t.TempDir()
	repo = filepath.Join(root, "repo")
	origin := filepath.Join(root, "origin.git")
	fakeState = filepath.Join(root, "fake")
	_ = os.MkdirAll(fakeState, 0o755)
	_ = os.MkdirAll(repo, 0o755)

	testdata, _ := filepath.Abs("testdata")
	t.Setenv("FACTORY_CONFIG_HOME", filepath.Join(root, "global")) // isolate from the user's config
	t.Setenv("FACTORY_GH", filepath.Join(testdata, "fake-gh.sh"))
	t.Setenv("FAKE_STATE", fakeState)
	t.Setenv("FAKE_MODE", mode)
	_ = os.Chmod(filepath.Join(testdata, "fake-gh.sh"), 0o755)

	sh(t, root, "git", "init", "-q", "--bare", origin)
	sh(t, repo, "git", "init", "-q", "-b", "main")
	sh(t, repo, "git", "config", "user.email", "factory@example.com")
	sh(t, repo, "git", "config", "user.name", "Factory Test")
	write(t, filepath.Join(repo, "go.mod"), "module demo\n\ngo 1.21\n")
	write(t, filepath.Join(repo, "main.go"), "package main\n\nfunc main() {}\n")
	write(t, filepath.Join(repo, "README.md"), "# demo\n")
	cfg := strings.Replace(fakeConfig, "%s", filepath.Join(testdata, "fake-agent.sh"), 1)
	write(t, filepath.Join(repo, ".factory", "config.yaml"), cfg)
	sh(t, repo, "git", "add", "-A")
	sh(t, repo, "git", "commit", "-q", "-m", "init")
	sh(t, repo, "git", "remote", "add", "origin", origin)
	sh(t, repo, "git", "push", "-q", "-u", "origin", "main")
	return repo, fakeState
}

func write(t *testing.T, path, content string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runUntilStop(t *testing.T, st *state.State) *state.State {
	t.Helper()
	r, err := NewRunner(st, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("run: %v\nstate error: %s", err, st.Error)
	}
	reloaded, err := state.Load(st.Repo, st.ID)
	if err != nil {
		t.Fatal(err)
	}
	return reloaded
}

func expectGate(t *testing.T, st *state.State, kind string) {
	t.Helper()
	if st.Status != state.StatusGated || st.Gate == nil || st.Gate.Kind != kind {
		t.Fatalf("expected gate %s, got status=%s gate=%+v error=%s", kind, st.Status, st.Gate, st.Error)
	}
}

func TestEndToEnd(t *testing.T) {
	repo, fake := setupRepo(t, "")
	st, err := Create(repo, state.Input{Kind: "prompt", Text: "add a greeter"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Spec + plan, then the plan gate.
	st = runUntilStop(t, st)
	expectGate(t, st, state.GatePlan)
	if len(st.Tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(st.Tasks))
	}

	// 2. Revise re-runs spec and plan with the feedback.
	if err := Revise(st, "please mention the revision"); err != nil {
		t.Fatal(err)
	}
	st = runUntilStop(t, st)
	expectGate(t, st, state.GatePlan)
	if !strings.Contains(st.ReadArtifact("spec.md"), "Revised per feedback") {
		t.Fatalf("spec did not get the feedback:\n%s", st.ReadArtifact("spec.md"))
	}

	// 3. Approve: parallel tasks, tests, a blocking review, a fix round, docs, then pre-PR gate.
	if err := Approve(st); err != nil {
		t.Fatal(err)
	}
	st = runUntilStop(t, st)
	if st.Gate != nil && st.Gate.Kind != state.GatePrePR {
		t.Log(st.ReadArtifact("tests.log"))
	}
	expectGate(t, st, state.GatePrePR)
	if st.FixIter != 1 {
		t.Errorf("expected exactly 1 fix round, got %d", st.FixIter)
	}
	for _, f := range []string{"greet.go", "add.go", "use.go", "add_test.go"} {
		if _, err := os.Stat(filepath.Join(st.Worktree, f)); err != nil {
			t.Errorf("missing %s in worktree", f)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(st.Worktree, "use.go")); !strings.Contains(string(b), "// reviewed") {
		t.Errorf("fix round did not run")
	}
	if log := st.ReadArtifact("tests.log"); !strings.Contains(log, "PASS: test") || strings.Contains(log, "FAIL") {
		t.Errorf("unexpected tests.log:\n%s", log)
	}
	body := st.ReadArtifact("pr-body.md")
	if !strings.Contains(body, "naming nit") || !strings.Contains(body, "t3") {
		t.Errorf("PR body lacks review notes or tasks:\n%s", body)
	}
	// The user's own checkout must be untouched.
	if _, err := os.Stat(filepath.Join(repo, "greet.go")); err == nil {
		t.Errorf("main checkout was modified")
	}

	// 4. Approve: push and open the PR.
	if err := Approve(st); err != nil {
		t.Fatal(err)
	}
	st = runUntilStop(t, st)
	if st.Status != state.StatusDone || st.PRURL == "" {
		t.Fatalf("expected done with a PR, got %s (%s)", st.Status, st.Error)
	}
	args, _ := os.ReadFile(filepath.Join(fake, "gh-args"))
	if !strings.Contains(string(args), "Add greeter and adder") || !strings.Contains(string(args), "main") {
		t.Errorf("unexpected gh args:\n%s", args)
	}
	remoteFiles := sh(t, repo, "git", "ls-tree", "-r", "--name-only", "origin/"+st.Branch)
	if !strings.Contains(remoteFiles, "use.go") {
		t.Errorf("branch on origin lacks use.go:\n%s", remoteFiles)
	}
	if _, err := os.Stat(st.Worktree); err == nil {
		t.Errorf("worktree should be removed after delivery")
	}
}

func TestParallelMergeConflictResolved(t *testing.T) {
	repo, _ := setupRepo(t, "conflict")
	st, err := Create(repo, state.Input{Kind: "prompt", Text: "shared helpers"}, []string{"pipeline.gates=[pre_pr]", "docs.enabled=false"})
	if err != nil {
		t.Fatal(err)
	}
	st = runUntilStop(t, st)
	expectGate(t, st, state.GatePrePR)
	b, err := os.ReadFile(filepath.Join(st.Worktree, "shared.go"))
	if err != nil || !strings.Contains(string(b), "func One") || !strings.Contains(string(b), "func Two") {
		t.Fatalf("conflict not resolved:\n%s", b)
	}
	logs, _ := os.ReadDir(st.LogsDir())
	found := false
	for _, l := range logs {
		if strings.Contains(l.Name(), "merge-t2") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a merge-resolution agent call")
	}
	if files, _ := (gitx.Git{Dir: st.Worktree}).ConflictedFiles(); len(files) > 0 {
		t.Errorf("unmerged files remain: %v", files)
	}
	if err := Abort(st); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetGate(t *testing.T) {
	repo, _ := setupRepo(t, "")
	st, err := Create(repo, state.Input{Kind: "prompt", Text: "x"}, []string{"budget.max_tokens=100"})
	if err != nil {
		t.Fatal(err)
	}
	st.Usage.InputTokens = 150 // pretend the agents already spent the budget
	_ = st.Save()
	st = runUntilStop(t, st)
	expectGate(t, st, state.GateBudget)
	if st.Stage != state.StageSpec {
		t.Fatalf("budget gate should hold the stage, got %s", st.Stage)
	}
	if err := Revise(st, "more"); err == nil {
		t.Errorf("revise should be refused at the budget gate")
	}
	if err := Approve(st); err != nil {
		t.Fatal(err)
	}
	st = runUntilStop(t, st)
	expectGate(t, st, state.GatePlan) // continued with the extra budget
	_ = Abort(st)
}
