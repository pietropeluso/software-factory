// Package hostcmd installs the /factory command into agent hosts (Claude Code, Codex).
package hostcmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const body = `You are the chat front-end for the ` + "`factory`" + ` CLI, a software factory that runs
spec → plan → implement → test → review → docs → pull request, with a configurable AI agent per role.
The CLI does all the work; your job is to relay commands, keep the user informed, and handle approvals.

Arguments: ` + "`{{ARGS}}`" + `

1. Run ` + "`factory {{ARGS}}`" + ` in the shell, passing the arguments through unchanged (keep quotes around
   free-text requests and feedback). With no arguments, run ` + "`factory status`" + `.
2. If the output contains a line ` + "`NEXT: factory wait <run-id>`" + ` (after run, approve, revise, resume):
   run ` + "`factory wait <run-id> --max 8m`" + ` with a shell timeout of at least 10 minutes. While it reports
   ` + "`status: running`" + `, give the user a one-line progress update from its last log lines and call it again.
3. When it reports ` + "`status: gated`" + `:
   - Read every file listed under ` + "`artifacts:`" + ` (for a directory, run ` + "`git -C <dir> diff --stat <base>`" + ` and
     skim the important changes).
   - Give the user a concise summary: for the plan gate, the spec's requirements and the task list;
     for the pre_pr gate, the PR title, the change summary, checks and remaining review notes;
     for other gates, the message and what each choice will do.
   - Ask the user to choose: approve, revise (with their feedback), or abort.
     NEVER approve, revise or abort on the user's behalf; wait for their answer.
   - Then run ` + "`factory approve <id>`" + `, ` + "`factory revise <id> \"<their feedback>\"`" + ` or ` + "`factory abort <id>`" + `,
     and continue from step 2.
4. ` + "`status: done`" + `: show the pull request URL. ` + "`status: failed`" + `: show the error and the last log lines, and
   suggest fixing the cause and running ` + "`/factory resume <id>`" + `.

Do not edit the repository yourself while a run is in progress: the factory works in its own git worktree.
Useful commands: ` + "`factory status [id]`, `factory logs <id> [name]`, `factory config`" + `.
`

const claudeTemplate = `---
description: Software factory - spec, plan, implement, test, review and open a PR, with a configurable agent per role
argument-hint: run "<request>" | run --issue <n> | run --spec <file> | status | approve | revise "<feedback>" | abort | resume
allowed-tools: Bash(factory:*), Bash(git -C:*), Read
---

`

const codexTemplate = `---
description: Software factory - spec, plan, implement, test, review and open a PR, with a configurable agent per role
argument-hint: run "<request>" | run --issue <n> | status | approve | revise "<feedback>" | abort | resume
---

`

// Target is a host command file to install.
type Target struct {
	Host string
	Path string
	Body string
}

// Targets returns the command files for the given hosts.
func Targets(repo string, claude, codex bool) ([]Target, error) {
	var out []Target
	if claude {
		out = append(out, Target{
			Host: "Claude Code",
			Path: filepath.Join(repo, ".claude", "commands", "factory.md"),
			Body: claudeTemplate + strings.ReplaceAll(body, "{{ARGS}}", "$ARGUMENTS"),
		})
	}
	if codex {
		home := os.Getenv("CODEX_HOME")
		if home == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			home = filepath.Join(h, ".codex")
		}
		out = append(out, Target{
			Host: "Codex",
			Path: filepath.Join(home, "prompts", "factory.md"),
			Body: codexTemplate + strings.ReplaceAll(body, "{{ARGS}}", "$ARGUMENTS"),
		})
	}
	return out, nil
}

// Install writes a target; existing files are kept unless force is set.
func Install(t Target, force bool) (string, error) {
	if _, err := os.Stat(t.Path); err == nil && !force {
		return fmt.Sprintf("kept existing %s command: %s (use --force to overwrite)", t.Host, t.Path), nil
	}
	if err := os.MkdirAll(filepath.Dir(t.Path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(t.Path, []byte(t.Body), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("installed %s command: %s", t.Host, t.Path), nil
}
