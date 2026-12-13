// Package agent runs AI coding agents (Claude Code, Codex, any CLI) headlessly.
package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"swf/internal/config"
)

// Request is one agent invocation.
type Request struct {
	Role     string
	Model    string
	Effort   string // reasoning level; empty = the agent's default
	WorkDir  string
	Prompt   string
	ReadOnly bool   // text-only role: the agent must not modify files
	TmpDir   string // scratch directory for prompt/output files
	LogPath  string // full transcript is written here
	RunID    string
}

// Usage is token usage reported by an agent (nil when unknown).
type Usage struct {
	InputTokens  int
	OutputTokens int
}

type Result struct {
	Output string
	Usage  *Usage
}

type Agent interface {
	Run(ctx context.Context, req Request) (*Result, error)
}

// New builds an adapter from its config.
func New(name string, c config.AgentConfig) (Agent, error) {
	switch c.Type {
	case "claude":
		return &claudeAgent{cfg: c}, nil
	case "codex":
		return &codexAgent{cfg: c}, nil
	case "cli":
		return &cliAgent{name: name, cfg: c}, nil
	}
	return nil, fmt.Errorf("agent %q: unknown type %q", name, c.Type)
}

// hostEnvPrefixes are variables set by a parent agent session (e.g. when /factory is
// launched from inside Claude Code). Child agents must start like a fresh terminal.
var hostEnvPrefixes = []string{"CLAUDECODE=", "CLAUDE_CODE_", "CLAUDE_PID=", "CLAUDE_AGENT_SDK_", "CLAUDE_EFFORT=", "CODEX_SANDBOX", "CODEX_THREAD_ID="}

func childEnv(extra map[string]string, req Request) []string {
	var env []string
outer:
	for _, kv := range os.Environ() {
		for _, p := range hostEnvPrefixes {
			if strings.HasPrefix(kv, p) {
				continue outer
			}
		}
		env = append(env, kv)
	}
	env = append(env, "FACTORY_ROLE="+req.Role, "FACTORY_RUN_ID="+req.RunID, "FACTORY_MODEL="+req.Model, "FACTORY_EFFORT="+req.Effort)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

// execResult captures a finished process.
type execResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// run executes argv in req.WorkDir, feeding stdin, logging everything to req.LogPath.
func run(ctx context.Context, argv []string, stdin string, env map[string]string, req Request) (*execResult, error) {
	var log io.Writer = io.Discard
	if req.LogPath != "" {
		f, err := os.Create(req.LogPath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		log = f
	}
	fmt.Fprintf(log, "# role: %s  model: %s  effort: %s  started: %s\n# workdir: %s\n# argv: %q\n\n## PROMPT\n%s\n\n## OUTPUT\n",
		req.Role, req.Model, orDefault(req.Effort, "default"), time.Now().Format(time.RFC3339), req.WorkDir, argv, req.Prompt)

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = req.WorkDir
	cmd.Env = childEnv(env, req)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, log)
	cmd.Stderr = io.MultiWriter(&stderr, log)
	err := cmd.Run()
	res := &execResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	fmt.Fprintf(log, "\n## EXIT %d at %s\n", res.ExitCode, time.Now().Format(time.RFC3339))
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return res, fmt.Errorf("%s: %w", argv[0], err)
		}
	}
	return res, nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func binOr(c config.AgentConfig, def string) string {
	if c.Bin != "" {
		return c.Bin
	}
	return def
}
