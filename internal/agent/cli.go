package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"swf/internal/config"
)

// cliAgent runs any command-line agent from a YAML command template.
type cliAgent struct {
	name string
	cfg  config.AgentConfig
}

func (a *cliAgent) Run(ctx context.Context, req Request) (*Result, error) {
	promptFile := filepath.Join(req.TmpDir, fmt.Sprintf("%s-%s-prompt.md", a.name, req.Role))
	outputFile := filepath.Join(req.TmpDir, fmt.Sprintf("%s-%s-output.md", a.name, req.Role))
	if err := os.WriteFile(promptFile, []byte(req.Prompt), 0o644); err != nil {
		return nil, err
	}
	_ = os.Remove(outputFile)

	repl := strings.NewReplacer("{model}", req.Model, "{effort}", req.Effort, "{prompt_file}", promptFile,
		"{output_file}", outputFile, "{workdir}", req.WorkDir, "{role}", req.Role)
	usesPromptFile := false
	var argv []string
	for _, arg := range a.cfg.Cmd {
		if strings.Contains(arg, "{prompt_file}") {
			usesPromptFile = true
		}
		argv = append(argv, repl.Replace(arg))
	}
	for _, arg := range a.cfg.Args {
		argv = append(argv, repl.Replace(arg))
	}
	stdin := req.Prompt
	if usesPromptFile {
		stdin = ""
	}
	res, err := run(ctx, argv, stdin, a.cfg.Env, req)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("%s: exit %d: %s", a.name, res.ExitCode, tail(res.Stderr+"\n"+res.Stdout, 600))
	}
	out := res.Stdout
	if a.cfg.Output == "file" {
		b, err := os.ReadFile(outputFile)
		if err != nil {
			return nil, fmt.Errorf("%s: expected output in {output_file}: %w", a.name, err)
		}
		out = string(b)
	}
	return &Result{Output: out}, nil
}
