# factory: a portable software development factory

`factory` turns a request, a spec file or a GitHub issue into a pull request. It runs a pipeline
of AI roles, and each role can use a different agent and model:

```
spec → planner → [gate] → implementer (parallel tasks) → tester → reviewer ‖ security → (fix loop) → docs → [gate] → PR
```

It works inside any git repository, either from a terminal (`factory ...`) or as `/factory` in
Claude Code and Codex. All work happens in a separate git worktree, so your checkout is never touched.
**Full install and usage guide (terminal, Claude Code, Codex): [docs/USAGE.md](docs/USAGE.md).**
Design details: [docs/DESIGN.md](docs/DESIGN.md).

## Install

```bash
make install            # builds and copies to ~/.local/bin/factory (PREFIX=... to change)
```

Requirements: `git`, `gh` (authenticated, for issues and PRs), and the agent CLIs you assign
(`claude`, `codex`, or any CLI you configure).

## Set up a repository

```bash
cd your-repo
factory init            # .factory/config.yaml, .gitignore entries, /factory for Claude Code and Codex
factory init --prompts  # also copy the role prompts into .factory/prompts/ to customize them
```

In Codex, custom prompts may appear as `/prompts:factory`, depending on the Codex version.

## Use

```bash
factory run "add rate limiting to the public API"
factory run --issue 123
factory run --spec docs/feature.md --set implementer=codex:gpt-5-codex
factory wait            # blocks until a gate, the end, or --max (default 8m)
factory approve         # continue past a gate
factory revise "split the migration into its own task"
factory status | logs [id] [name] | abort [id] | resume [id]
factory dashboard start --open    # live kanban of all runs across repositories
```

Run ids can be abbreviated to a unique prefix. With no id, the latest run is used.

### Gates

| Gate | When | approve | revise "<text>" |
|---|---|---|---|
| `plan` | spec and plan are ready | start implementation | re-run spec and plan with your feedback |
| `pre_pr` | everything passed, PR body ready | push and open the PR | fix loop with your change request |
| `fix_limit` | `max_fix_iterations` used up | continue despite open findings | new fix loop with your guidance |
| `merge_failed` | parallel tasks conflicted and the agent could not resolve it | redo remaining tasks one at a time | same, with your guidance |
| `budget` | `budget.max_tokens` reached | allow another `max_tokens` | (not available) |

## Configure

Layers, lowest to highest precedence: built-in defaults, `~/.config/factory/config.yaml`,
`.factory/config.yaml`, then `--set`. `factory config` prints the effective result.

```yaml
roles:
  # every enabled role needs an exact model version (aliases such as "opus" are rejected)
  # and may set a reasoning level: claude low|medium|high|xhigh|max, codex none|minimal|low|medium|high|xhigh
  reviewer:    { agent: claude, model: claude-opus-5-5, effort: xhigh }
  implementer: { agent: codex, model: gpt-5-codex, effort: high }   # switching agent drops the inherited model and effort
  docs:        { enabled: false }                     # security and docs are optional
agents:
  aider:                                              # any CLI, no recompiling
    type: cli
    agentic: true                                     # false = text-only roles (spec, planner, reviewer, security)
    cmd: ["aider", "--model", "{model}", "--reasoning-effort", "{effort}", "--message-file", "{prompt_file}", "--yes"]
    output: stdout                                    # or "file" → read {output_file}
pipeline: { gates: [plan, pre_pr], max_fix_iterations: 3, max_parallel_tasks: 3 }
budget:   { max_tokens: 1000000 }
commands: { test: "make test" }                       # otherwise auto-detected
```

Text-only roles run read-only: Claude with `--permission-mode dontAsk` and only Read, Grep and Glob allowed,
Codex with `--sandbox read-only`. Code-writing roles use `permission_mode` (Claude, default `auto`) or
`sandbox` (Codex, default `workspace-write`) from the agent's config.

## Develop

```bash
make test               # unit tests + end-to-end pipeline tests with a scripted fake agent
```
