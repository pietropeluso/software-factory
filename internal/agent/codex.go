package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"swf/internal/config"
)

// codexAgent drives the Codex CLI: codex exec --json.
type codexAgent struct{ cfg config.AgentConfig }

type codexEvent struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage *struct {
		InputTokens       int `json:"input_tokens"`
		CachedInputTokens int `json:"cached_input_tokens"`
		OutputTokens      int `json:"output_tokens"`
	} `json:"usage"`
}

func (a *codexAgent) Run(ctx context.Context, req Request) (*Result, error) {
	outFile := filepath.Join(req.TmpDir, fmt.Sprintf("codex-%s-last.txt", req.Role))
	_ = os.Remove(outFile)
	sandbox := "read-only"
	if !req.ReadOnly {
		sandbox = a.cfg.Sandbox
		if sandbox == "" {
			sandbox = "workspace-write"
		}
	}
	argv := []string{binOr(a.cfg, "codex"), "exec", "--json", "--skip-git-repo-check",
		"-C", req.WorkDir, "-s", sandbox, "-o", outFile}
	if req.Model != "" {
		argv = append(argv, "-m", req.Model)
	}
	if req.Effort != "" {
		argv = append(argv, "-c", fmt.Sprintf("model_reasoning_effort=%q", req.Effort))
	}
	argv = append(argv, a.cfg.Args...)
	argv = append(argv, "-") // prompt from stdin

	res, err := run(ctx, argv, req.Prompt, a.cfg.Env, req)
	if err != nil {
		return nil, err
	}
	var usage *Usage
	var failure string
	for _, line := range strings.Split(res.Stdout, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev codexEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "turn.completed":
			if ev.Usage != nil {
				if usage == nil {
					usage = &Usage{}
				}
				usage.InputTokens += ev.Usage.InputTokens - ev.Usage.CachedInputTokens
				usage.OutputTokens += ev.Usage.OutputTokens
			}
		case "turn.failed":
			if ev.Error != nil {
				failure = ev.Error.Message
			}
		case "error":
			if failure == "" {
				failure = ev.Message
			}
		}
	}
	if failure != "" {
		return nil, fmt.Errorf("codex: %s", failure)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("codex: exit %d: %s", res.ExitCode, tail(res.Stderr, 600))
	}
	b, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("codex: no final message: %w", err)
	}
	return &Result{Output: string(b), Usage: usage}, nil
}
