package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"swf/internal/config"
)

// claudeAgent drives Claude Code: claude -p --output-format json.
type claudeAgent struct{ cfg config.AgentConfig }

type claudeResult struct {
	Type    string `json:"type"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	Usage   struct {
		InputTokens              int `json:"input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		OutputTokens             int `json:"output_tokens"`
	} `json:"usage"`
}

func (a *claudeAgent) Run(ctx context.Context, req Request) (*Result, error) {
	argv := []string{binOr(a.cfg, "claude"), "-p", "--output-format", "json"}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	if req.Effort != "" {
		argv = append(argv, "--effort", req.Effort)
	}
	if req.ReadOnly {
		// Text-only roles may read the repository but not change it.
		argv = append(argv, "--permission-mode", "dontAsk", "--allowedTools", "Read,Grep,Glob")
	} else {
		mode := a.cfg.PermissionMode
		if mode == "" {
			mode = "auto"
		}
		argv = append(argv, "--permission-mode", mode)
	}
	argv = append(argv, a.cfg.Args...)

	res, err := run(ctx, argv, req.Prompt, a.cfg.Env, req)
	if err != nil {
		return nil, err
	}
	out := strings.TrimSpace(res.Stdout)
	// The JSON result is the last line of stdout.
	if i := strings.LastIndex(out, "\n{"); i >= 0 {
		out = out[i+1:]
	}
	var r claudeResult
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return nil, fmt.Errorf("claude: exit %d, unreadable output: %s %s", res.ExitCode, tail(res.Stdout, 400), tail(res.Stderr, 400))
	}
	if r.IsError || res.ExitCode != 0 {
		return nil, fmt.Errorf("claude: %s", tail(r.Result+" "+res.Stderr, 600))
	}
	return &Result{
		Output: r.Result,
		Usage: &Usage{
			// Cache reads are excluded: they are re-reads of context already counted.
			InputTokens:  r.Usage.InputTokens + r.Usage.CacheCreationInputTokens,
			OutputTokens: r.Usage.OutputTokens,
		},
	}, nil
}
