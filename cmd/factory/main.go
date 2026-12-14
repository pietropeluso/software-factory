// Command factory is a portable software development factory: it drives a
// spec → plan → implement → test → review → PR pipeline with a configurable AI agent per role.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"swf/internal/config"
	"swf/internal/detect"
	"swf/internal/gitx"
	"swf/internal/hostcmd"
	"swf/internal/pipeline"
	"swf/internal/prompts"
	"swf/internal/registry"
	"swf/internal/state"
)

const version = "0.4.0"

const usage = `factory — software development factory

Usage:
  factory init [--no-claude] [--no-codex] [--prompts] [--force]
  factory config [--set role=agent:model[@effort]]... [--path]
  factory run "<request>" | --issue <n> | --spec <file>  [--set k=v]... [--foreground]
  factory wait [id] [--max 8m]
  factory status [id] [--json]
  factory logs [id] [name]
  factory approve [id]
  factory revise [id] "<feedback>"
  factory abort [id]
  factory resume [id]
  factory dashboard [start|stop|status|open|repos|add|remove]
  factory version

--set examples:
  --set implementer=codex:gpt-5-codex@high   assign agent, exact model (and effort) to a role
  --set reviewer.effort=xhigh           change a role's reasoning level
  --set docs.enabled=false              disable an optional role (security, docs)
  --set pipeline.max_parallel_tasks=1   any config key

Run ids may be abbreviated to a unique prefix; omitted means the latest run.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "init":
		err = cmdInit(args)
	case "config":
		err = cmdConfig(args)
	case "run":
		err = cmdRun(args)
	case "wait":
		err = cmdWait(args)
	case "status":
		err = cmdStatus(args)
	case "logs":
		err = cmdLogs(args)
	case "approve":
		err = cmdGate(args, "approve")
	case "revise":
		err = cmdGate(args, "revise")
	case "abort":
		err = cmdAbort(args)
	case "resume":
		err = cmdResume(args)
	case "dashboard":
		err = cmdDashboard(args)
	case "__worker":
		err = cmdWorker(args)
	case "version", "--version", "-v":
		fmt.Println("factory", version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// ---- argument parsing (flags may appear anywhere) ----

type opts struct {
	pos   []string
	vals  map[string][]string
	bools map[string]bool
}

func parse(args []string, valueFlags, boolFlags []string) (*opts, error) {
	o := &opts{vals: map[string][]string{}, bools: map[string]bool{}}
	isVal := map[string]bool{}
	for _, f := range valueFlags {
		isVal[f] = true
	}
	isBool := map[string]bool{}
	for _, f := range boolFlags {
		isBool[f] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			o.pos = append(o.pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "--") {
			o.pos = append(o.pos, a)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		switch {
		case isBool[name]:
			o.bools[name] = true
		case isVal[name]:
			if !hasVal {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("--%s needs a value", name)
				}
				i++
				val = args[i]
			}
			o.vals[name] = append(o.vals[name], val)
		default:
			return nil, fmt.Errorf("unknown flag --%s", name)
		}
	}
	return o, nil
}

func (o *opts) val(name string) string {
	if v := o.vals[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

func repoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return gitx.RepoRoot(wd)
}

func resolve(id string) (*state.State, error) {
	repo, err := repoRoot()
	if err != nil {
		return nil, err
	}
	return state.Resolve(repo, id)
}

// ---- init ----

func cmdInit(args []string) error {
	o, err := parse(args, nil, []string{"no-claude", "no-codex", "prompts", "force"})
	if err != nil {
		return err
	}
	repo, err := repoRoot()
	if err != nil {
		return err
	}
	cfgPath := config.RepoPath(repo)
	if _, err := os.Stat(cfgPath); err == nil && !o.bools["force"] {
		fmt.Println("kept existing", cfgPath)
	} else {
		cmds := detect.Commands(repo, config.Commands{})
		var lines []string
		for _, kv := range [][2]string{{"build", cmds.Build}, {"lint", cmds.Lint}, {"test", cmds.Test}} {
			if kv[1] != "" {
				lines = append(lines, fmt.Sprintf("  # %s: %q   (detected)", kv[0], kv[1]))
			} else {
				lines = append(lines, fmt.Sprintf("  # %s: \"\"   (nothing detected)", kv[0]))
			}
		}
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(cfgPath, []byte(fmt.Sprintf(config.RepoTemplate, strings.Join(lines, "\n"))), 0o644); err != nil {
			return err
		}
		fmt.Println("wrote", cfgPath)
	}
	if added, err := registry.Add(repo); err == nil && added {
		fmt.Println("added to the dashboard's repository list:", registry.Path())
	}
	if changed, err := gitx.AppendLines(filepath.Join(repo, ".gitignore"), ".factory/runs/", ".factory/worktrees/"); err != nil {
		return err
	} else if changed {
		fmt.Println("updated .gitignore")
	}
	if o.bools["prompts"] {
		dir := filepath.Join(repo, ".factory", "prompts")
		_ = os.MkdirAll(dir, 0o755)
		for _, role := range config.Roles {
			p := filepath.Join(dir, role+".md")
			if _, err := os.Stat(p); err == nil && !o.bools["force"] {
				continue
			}
			if err := os.WriteFile(p, []byte(prompts.Builtin(role)), 0o644); err != nil {
				return err
			}
		}
		fmt.Println("wrote role prompts to", dir, "(edit them to customize; delete one to use the built-in)")
	}
	targets, err := hostcmd.Targets(repo, !o.bools["no-claude"], !o.bools["no-codex"])
	if err != nil {
		return err
	}
	for _, t := range targets {
		msg, err := hostcmd.Install(t, o.bools["force"])
		if err != nil {
			return err
		}
		fmt.Println(msg)
	}
	if _, err := exec.LookPath("factory"); err != nil {
		fmt.Println("\nnote: `factory` is not on your PATH; host commands need it. Run `make install` in the factory repo.")
	}
	return nil
}

// ---- config ----

func cmdConfig(args []string) error {
	o, err := parse(args, []string{"set"}, []string{"path"})
	if err != nil {
		return err
	}
	repo, err := repoRoot()
	if err != nil {
		return err
	}
	if o.bools["path"] {
		fmt.Println("global:", config.GlobalPath())
		fmt.Println("repo:  ", config.RepoPath(repo))
		return nil
	}
	cfg, err := config.Load(repo, o.vals["set"])
	if err != nil {
		return err
	}
	fmt.Print(cfg.YAML())
	cmds := detect.Commands(repo, cfg.Commands)
	fmt.Printf("# effective commands (detected + configured):\n#   build: %q\n#   lint:  %q\n#   test:  %q\n", cmds.Build, cmds.Lint, cmds.Test)
	return nil
}

// ---- run ----

func cmdRun(args []string) error {
	o, err := parse(args, []string{"issue", "spec", "set"}, []string{"foreground"})
	if err != nil {
		return err
	}
	repo, err := repoRoot()
	if err != nil {
		return err
	}
	var in state.Input
	switch {
	case o.val("issue") != "":
		n, err := strconv.Atoi(strings.TrimPrefix(o.val("issue"), "#"))
		if err != nil {
			return fmt.Errorf("--issue must be a number")
		}
		in = state.Input{Kind: "issue", Issue: n}
	case o.val("spec") != "":
		p := o.val("spec")
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		in = state.Input{Kind: "spec", Path: p, Text: string(b)}
	case len(o.pos) > 0:
		in = state.Input{Kind: "prompt", Text: strings.Join(o.pos, " ")}
	default:
		return errors.New(`run needs a request: factory run "<request>" | --issue <n> | --spec <file>`)
	}
	if len(o.pos) > 0 && in.Kind != "prompt" {
		in.Text += "\n\nAdditional instructions: " + strings.Join(o.pos, " ")
	}
	st, err := pipeline.Create(repo, in, o.vals["set"])
	if err != nil {
		return err
	}
	fmt.Printf("run: %s\nbranch: %s\nworktree: %s\n", st.ID, st.Branch, st.Worktree)
	return start(st, o.bools["foreground"])
}

// start runs the pipeline in the foreground or in a detached worker.
func start(st *state.State, foreground bool) error {
	if foreground {
		return work(st)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logf, err := os.OpenFile(st.Path("worker.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(self, "__worker", st.Repo, st.ID)
	cmd.Dir = st.Repo
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	fmt.Printf("started in the background (pid %d)\nNEXT: factory wait %s\n", pid, st.ID)
	return nil
}

func cmdWorker(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: factory __worker <repo> <id>")
	}
	st, err := state.Load(args[0], args[1])
	if err != nil {
		return err
	}
	return work(st)
}

func work(st *state.State) error {
	if err := st.Update(func(s *state.State) { s.PID = os.Getpid() }); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	r, err := pipeline.NewRunner(st, os.Stdout)
	if err != nil {
		_ = st.Update(func(s *state.State) { s.Status = state.StatusFailed; s.Error = err.Error(); s.PID = 0 })
		return err
	}
	return r.Run(ctx)
}

// ---- wait / status ----

func cmdWait(args []string) error {
	o, err := parse(args, []string{"max"}, nil)
	if err != nil {
		return err
	}
	max := 8 * time.Minute
	if v := o.val("max"); v != "" {
		if max, err = time.ParseDuration(v); err != nil {
			return fmt.Errorf("--max: %w", err)
		}
	}
	st, err := resolve(first(o.pos))
	if err != nil {
		return err
	}
	deadline := time.Now().Add(max)
	for {
		st, err = state.Load(st.Repo, st.ID)
		if err != nil {
			return err
		}
		if st.Status != state.StatusRunning || time.Now().After(deadline) || workerGone(st) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	printStatus(st, true)
	return nil
}

// workerGone: running, but no live worker (crashed or machine slept and process died).
func workerGone(st *state.State) bool { return st.Interrupted() }

func printStatus(st *state.State, withLog bool) {
	status := st.Status
	if workerGone(st) {
		status = "interrupted"
	}
	fmt.Printf("run: %s\nstatus: %s\nstage: %s\nbranch: %s\n", st.ID, status, st.Stage, st.Branch)
	if len(st.Tasks) > 0 {
		done := 0
		for _, t := range st.Tasks {
			if t.Status == state.TaskDone {
				done++
			}
		}
		fmt.Printf("tasks: %d/%d done\n", done, len(st.Tasks))
	}
	if st.FixIter > 0 {
		fmt.Printf("fix_rounds: %d\n", st.FixIter)
	}
	fmt.Printf("tokens: %d (in %d, out %d", st.Usage.Total(), st.Usage.InputTokens, st.Usage.OutputTokens)
	if st.Usage.UnknownCalls > 0 {
		fmt.Printf(", %d call(s) unreported", st.Usage.UnknownCalls)
	}
	fmt.Println(")")
	if st.Gate != nil {
		fmt.Printf("gate: %s\nmessage: %s\n", st.Gate.Kind, st.Gate.Message)
		if len(st.Gate.Artifacts) > 0 {
			fmt.Println("artifacts:")
			for _, a := range st.Gate.Artifacts {
				fmt.Println("  -", a)
			}
		}
		fmt.Printf("base: %s\nchoices: factory approve %s | factory revise %s \"<feedback>\" | factory abort %s\n", st.BaseCommit, st.ID, st.ID, st.ID)
	}
	if st.Error != "" {
		fmt.Printf("error: %s\n", st.Error)
	}
	if status == "interrupted" {
		fmt.Printf("note: the worker is no longer running. Continue with: factory resume %s\n", st.ID)
	}
	if st.PRURL != "" {
		fmt.Printf("pr: %s\n", st.PRURL)
	}
	if withLog {
		if b, err := os.ReadFile(st.Path("worker.log")); err == nil {
			lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
			if len(lines) > 8 {
				lines = lines[len(lines)-8:]
			}
			fmt.Println("recent:")
			for _, l := range lines {
				fmt.Println("  " + l)
			}
		}
	}
	if st.Status == state.StatusRunning && !workerGone(st) {
		fmt.Printf("NEXT: factory wait %s\n", st.ID)
	}
}

func cmdStatus(args []string) error {
	o, err := parse(args, nil, []string{"json"})
	if err != nil {
		return err
	}
	repo, err := repoRoot()
	if err != nil {
		return err
	}
	if len(o.pos) > 0 {
		st, err := state.Resolve(repo, o.pos[0])
		if err != nil {
			return err
		}
		if o.bools["json"] {
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		printStatus(st, true)
		return nil
	}
	all, err := state.List(repo)
	if err != nil {
		return err
	}
	if o.bools["json"] {
		b, _ := json.MarshalIndent(all, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if len(all) == 0 {
		fmt.Println(`no runs yet. Start one with: factory run "<request>"`)
		return nil
	}
	fmt.Printf("%-48s %-12s %-10s %-12s %10s  %s\n", "RUN", "STATUS", "STAGE", "GATE", "TOKENS", "UPDATED")
	for _, st := range all {
		gate, status := "", st.Status
		if st.Gate != nil {
			gate = st.Gate.Kind
		}
		if workerGone(st) {
			status = "interrupted"
		}
		fmt.Printf("%-48s %-12s %-10s %-12s %10d  %s\n", st.ID, status, st.Stage, gate, st.Usage.Total(), st.Updated.Format("01-02 15:04"))
	}
	return nil
}

func cmdLogs(args []string) error {
	o, err := parse(args, nil, nil)
	if err != nil {
		return err
	}
	st, err := resolve(first(o.pos))
	if err != nil {
		return err
	}
	if len(o.pos) >= 2 {
		matches, _ := filepath.Glob(filepath.Join(st.LogsDir(), "*"+o.pos[1]+"*"))
		if o.pos[1] == "worker" {
			matches = []string{st.Path("worker.log")}
		}
		if len(matches) == 0 {
			return fmt.Errorf("no log matching %q", o.pos[1])
		}
		for _, m := range matches {
			b, err := os.ReadFile(m)
			if err != nil {
				return err
			}
			fmt.Printf("==> %s <==\n%s\n", m, b)
		}
		return nil
	}
	fmt.Println("run directory:", st.Dir())
	entries, _ := os.ReadDir(st.Dir())
	for _, e := range entries {
		if !e.IsDir() {
			fmt.Println("  artifact:", e.Name())
		}
	}
	logs, _ := os.ReadDir(st.LogsDir())
	for _, e := range logs {
		fmt.Println("  log:", e.Name())
	}
	fmt.Printf("show one with: factory logs %s <name>   (or \"worker\" for the pipeline log)\n", st.ID)
	return nil
}

// ---- gates ----

func cmdGate(args []string, action string) error {
	o, err := parse(args, nil, []string{"foreground"})
	if err != nil {
		return err
	}
	var id, feedback string
	switch {
	case action == "approve":
		id = first(o.pos)
	case len(o.pos) >= 2:
		id, feedback = o.pos[0], strings.Join(o.pos[1:], " ")
	case len(o.pos) == 1:
		feedback = o.pos[0]
	}
	st, err := resolve(id)
	if err != nil {
		return err
	}
	if action == "approve" {
		err = pipeline.Approve(st)
	} else {
		err = pipeline.Revise(st, feedback)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%sd run %s\n", action, st.ID)
	return start(st, o.bools["foreground"])
}

func cmdAbort(args []string) error {
	st, err := resolve(first(args))
	if err != nil {
		return err
	}
	if st.Status == state.StatusDone || st.Status == state.StatusAborted {
		return fmt.Errorf("run %s is already %s", st.ID, st.Status)
	}
	if err := pipeline.Abort(st); err != nil {
		return err
	}
	fmt.Printf("aborted run %s (branch %s kept; delete it with: git branch -D %s)\n", st.ID, st.Branch, st.Branch)
	return nil
}

func cmdResume(args []string) error {
	o, err := parse(args, nil, []string{"foreground"})
	if err != nil {
		return err
	}
	st, err := resolve(first(o.pos))
	if err != nil {
		return err
	}
	if err := pipeline.PrepareResume(st); err != nil {
		return err
	}
	fmt.Printf("resuming run %s at stage %s\n", st.ID, st.Stage)
	return start(st, o.bools["foreground"])
}

func first(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}
