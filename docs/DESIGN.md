# Software Factory (`factory`) — Design v1

Status: **all decisions made, ready to implement**

## 1. Goal

A portable "software development factory" that runs inside any existing git repository.
It drives a multi-role pipeline (spec → plan → implement → test → review → deliver) in which
**each role can be assigned a different AI agent and model**. It is invoked as `/factory ...`
from Claude Code or Codex, or as `factory ...` from a terminal.

## 2. Decisions so far

| Area | Decision |
|---|---|
| Architecture | **Hybrid**: Go binary `factory` does all orchestration. Thin `/factory` command files in each host only relay arguments and gates |
| Language | Go |
| Roles | spec, planner, implementer, tester, reviewer, security, docs (reviewer, security and docs are **separate** roles, each can be turned on or off) |
| Autonomy | Gates at key points: **after spec+plan** and **before PR** (plus a budget gate, §8) |
| Raw (non-agentic) models | Text-only roles. **Deferred to v2** (no Ollama/llama.cpp/HTTP adapter in v1) |
| v1 adapters | `claude` (Claude Code), `codex` (Codex CLI), **generic CLI** (YAML command template) |
| Config | YAML, layered: `~/.config/factory/config.yaml` → `<repo>/.factory/config.yaml` → CLI `--set role=agent:model[@effort]` |
| Isolation | One **git worktree + branch per run**. The user's working copy is never touched |
| Inputs | Free-text prompt, markdown spec file, GitHub issue (`gh`) |
| Output | Push branch and **open a GitHub PR** (`gh`) |
| Git hosts | GitHub only (v1) |
| Gate UX | Pause & resume: state is saved and `/factory approve` / `revise "<feedback>"` / `abort` continues |
| Subcommands | `init`, `config`, `run`, `wait`, `status`, `logs`, `approve`, `revise`, `abort`, `resume` |
| Fix loop | Automatic. Reviewer, security and test findings go back to the implementer, capped at N iterations (default 3), then a gate |
| Task execution | **Parallel where safe**: independent tasks run in sub-worktrees and are merged into the run branch |
| Merge conflicts | The implementer agent resolves them, then tests run again. If that fails, a gate |
| Build/test commands | Auto-detected (go.mod, package.json, Makefile, pyproject, Cargo.toml, ...) and overridable in config |
| Limits | **Token/cost budget only**. Reaching the cap opens a gate (approve more budget or abort) |
| Run artifacts | `.factory/runs/<id>/` is **gitignored**. Spec, plan summary and review go into the PR body |
| Role prompts | Embedded defaults. Each can be overridden with `.factory/prompts/<role>.md` |
| Crash recovery | **Resumable**: state is saved after every stage and task, and `factory resume <id>` continues |
| Host commands | `factory init` installs them for **Claude Code** and **Codex** |
| Distribution | Local build only (`make build`) for now |

## 3. Pipeline

```
intake ─► spec ─► planner ─► [GATE: plan] ─► implement (task DAG, parallel)
                                                  │
                                                  ▼
                                   merge sub-worktrees (conflicts → implementer)
                                                  │
                                                  ▼
            ┌──────────── tester (write + run tests) ◄──────────┐
            ▼                                                   │ findings
   reviewer ‖ security ‖ docs ──── blocking findings? ──yes─► implementer (≤ N loops)
            │ no
            ▼
     [GATE: pre-PR] ─► deliver (push + gh pr create)
```

- **intake** (deterministic, no agent): normalizes the input into `request.md`. A prompt is used as is. A `--spec` file is copied. `--issue N` is fetched with `gh issue view N --json title,body,comments`.
- **spec** → `spec.md`: requirements and acceptance criteria.
- **planner** → `plan.md` (for humans) and `plan.json` (for the machine):
  ```json
  {"tasks":[{"id":"t1","title":"...","description":"...","files":["pkg/x.go"],"depends_on":[]}]}
  ```
  The binary validates the JSON. Tasks whose dependencies are satisfied and whose `files` sets don't overlap run in parallel.
- **implement**: each task runs in a sub-worktree branched from the run branch, then everything is merged back.
- **tester**: writes and updates tests, then runs the detected or configured `build`, `lint` and `test` commands. Commands are run by the binary, so exit codes are trustworthy.
- **reviewer / security / docs**: run in parallel on the run branch's diff. Reviewer and security write `review.md` / `security.md` with structured findings (`blocking` / `minor`; `minor` findings go to `minor-findings.md` as non-blocking notes). Docs edits docs directly.
- **deliver**: pushes the branch and opens the PR. The body is built from spec, plan summary, test results, review summary and cost.

## 4. Roles and capabilities

| Role | Writes code? | Needs an agentic agent? |
|---|---|---|
| spec, planner, reviewer, security | no (artifact only) | no |
| implementer, tester, docs | yes | **yes** |

Every adapter declares `agentic: true|false`. Config validation refuses to assign a non-agentic agent to a code-writing role.

## 5. Configuration

```yaml
# .factory/config.yaml (repo) — overrides ~/.config/factory/config.yaml
roles:
  spec:        { agent: claude, model: claude-opus-5-5,   effort: high }
  planner:     { agent: claude, model: claude-opus-5-5,   effort: high }
  implementer: { agent: claude, model: claude-sonnet-5-5, effort: medium }
  tester:      { agent: claude, model: claude-sonnet-5-5, effort: medium }
  reviewer:    { agent: claude, model: claude-opus-5-5,   effort: high }
  security:    { agent: claude, model: claude-opus-5-5,   effort: high, enabled: true }
  docs:        { agent: claude, model: claude-haiku-5-5,  effort: low,  enabled: true }

agents:
  # built-ins (claude, codex) need no entry. Custom generic CLI agent:
  aider:
    type: cli
    agentic: true
    cmd: ["aider", "--model", "{model}", "--reasoning-effort", "{effort}", "--message-file", "{prompt_file}", "--yes"]
    output: stdout            # or: file:{output_file}
    usage: none               # or a JSON path to a usage block

pipeline:
  gates: [plan, pre_pr]
  max_fix_iterations: 3
  max_parallel_tasks: 3

commands:                     # optional. Auto-detected when omitted
  build: "go build ./..."
  test:  "go test ./..."
  lint:  "golangci-lint run"

budget:
  max_tokens: 1000000         # opens the budget gate when exceeded
  
github:
  base_branch: main           # default: the repo's default branch
  draft_pr: false
```

CLI override: `factory run "..." --set implementer=claude:claude-sonnet-5-5@high --set reviewer.effort=xhigh --set docs.enabled=false`.

Every enabled role must name an exact model version; aliases (`opus`, `sonnet`, `haiku`, anything
without a version number, and for Claude anything that is not a `claude-…` ID) fail validation.
`effort` is optional and validated per agent type: claude `low|medium|high|xhigh|max`, codex
`none|minimal|low|medium|high|xhigh`; a cli agent must use the `{effort}` placeholder to accept one.

## 6. Agent adapters

```go
type Agent interface {
    Name() string
    Agentic() bool
    Run(ctx context.Context, req Request) (Result, error)
}
type Request struct {
    Role, Model, Effort, WorkDir, Prompt, PromptFile, OutputFile string
}
type Result struct {
    Output  string        // final message / artifact text
    Usage   *Usage        // nil if unknown
    LogPath string        // full transcript
}
```

- **claude**: `claude -p --output-format json --model <m> [--effort <e>] [--permission-mode ...]` run in WorkDir. Cost and tokens come from the JSON result.
- **codex**: `codex exec --json -m <m> [-c model_reasoning_effort="<e>"] --cd <WorkDir> [--sandbox workspace-write]`. Usage is taken from the JSONL events.
- **cli (generic)**: a command template with `{model}`, `{effort}`, `{prompt_file}`, `{output_file}`, `{workdir}` placeholders.

## 7. Run state and layout

```
.factory/
  config.yaml          (committed)
  prompts/<role>.md    (optional, committed)
  runs/<id>/           (gitignored)
    state.json         stage, task statuses, iteration counts, usage, gate
    request.md spec.md plan.md plan.json review.md security.md tests.log
    logs/<stage>-<task>-<n>.log
  worktrees/<id>/...   (gitignored. Location: see §12)
```

`state.json` is written atomically after each stage and task transition. `resume` reloads it and skips completed steps.

## 8. Gates

A gate saves `state.json` with `gate: {kind, message}` and the process exits with a distinct status. Kinds:
`plan`, `pre_pr`, `fix_limit` (loop cap hit), `merge_failed`, `budget`.
`approve` continues. `revise "<text>"` re-runs the gated stage with the feedback appended. `abort` removes the worktrees and marks the run aborted.

## 9. Host integration

`factory init` will:
1. create `.factory/config.yaml` (asks for or detects the role mapping and commands) and add `.factory/runs` and `.factory/worktrees` to `.gitignore`;
2. write `.claude/commands/factory.md`, which relays `$ARGUMENTS` to the binary and, at a gate, shows the artifact and asks for approval or revision;
3. write `~/.codex/prompts/factory.md` (Codex custom prompts are user-level).

## 10. Package layout

```
cmd/factory/           main, cobra commands
internal/config/       layered YAML loading, --set, validation
internal/agent/        interface, claude, codex, cli adapters
internal/pipeline/     stages, DAG scheduler, fix loop, gates
internal/state/        state.json persistence, resume
internal/gitx/         worktrees, branches, merges
internal/github/       gh wrapper (issues, push, PR)
internal/detect/       build/test/lint auto-detection
internal/prompts/      embedded default prompts (embed.FS) + overrides
internal/hostcmd/      Claude Code / Codex command file templates
```

## 11. Out of scope for v1

Ollama, llama.cpp and HTTP adapters for raw models; Cursor, Gemini and other host commands; GitLab;
Jira and Linear; timeouts, protected paths, permission policies; release packaging.

## 12. Resolved decisions

Implementation notes (settled while building v1):
- Agents launched by the factory get a clean environment: variables of a parent Claude Code or Codex
  session (`CLAUDECODE`, `CLAUDE_CODE_*`, `CODEX_SANDBOX*` and others) are removed, so nested runs
  behave like a fresh terminal.
- Text-only roles are enforced as read-only (Claude: `dontAsk` + Read/Grep/Glob; Codex: `read-only` sandbox).
  Code-writing roles default to Claude `--permission-mode auto` / Codex `workspace-write`, configurable per agent.
- Token accounting counts input + output tokens. For Claude, cache *reads* are excluded (they re-read
  context already counted); for Codex, cached input tokens are excluded the same way.
- Switching a role to another agent drops the inherited model and effort; the new model must be named.
- Run data is also added to `.git/info/exclude`, so it never shows in `git status` even before
  `factory init` updates `.gitignore`.
- The tester agent writes tests once; later fix rounds re-run only the build/lint/test commands.

0. **Built-in defaults** (used when no config sets them): every role uses the `claude` agent;
   `claude-opus-5-5`@high for spec, planner, reviewer and security, `claude-sonnet-5-5`@medium for
   implementer and tester, `claude-haiku-5-5`@low for docs.
   `budget.max_tokens: 1000000`, `max_parallel_tasks: 3`, `max_fix_iterations: 3`.

1. **Go module path:** `swf` (local only for now).
2. **Long runs:** `factory run` starts a **detached background worker** and prints the run id.
   `factory wait <id> [--max 8m]` blocks until a gate, the end of the run, or the timeout, then prints the state.
   The host command calls `wait` in a loop. This avoids host shell timeouts.
3. **Budget unit:** **tokens** (input + output, summed across every agent that reports usage). `budget.max_tokens` in config.
4. **Worktrees:** inside the repo at `.factory/worktrees/<id>`, gitignored.

## 13. Dashboard (added after v1)

Decisions: local web server with WebSocket live updates; view + gate actions + starting runs;
kanban by stage with one swimlane per repository; cards open a detail panel; repositories are
auto-registered; runs as a background service; no notifications.

- **Registry:** `~/.config/factory/repos.yaml`, appended by `factory init` and `factory run`
  (`factory dashboard add|remove|repos` to manage).
- **Server:** `factory dashboard serve` (foreground) / `start` (detached; pid and URL in
  `~/.config/factory/dashboard.json`, log in `dashboard.log`) / `stop` / `status` / `open`. Default port 7788,
  bound to 127.0.0.1. Page, styles and script are one embedded HTML file: no build step, no CDN.
- **Live updates:** every second the server rebuilds a snapshot from all registered repositories'
  `state.json` files and pushes it over `/ws` only when it changed. Each client keeps only the newest snapshot.
- **Columns:** Needs you (gated) · Spec & plan (intake/spec/plan) · Coding (implement/fix) · Testing ·
  Review (review/docs) · Opening PR (pre_pr/deliver) · PR open (done) · Merged (done, and `gh pr view` says
  MERGED; asked off the refresh loop at most every 2 minutes, cached in memory, never re-asked once merged) ·
  Failed / stopped (failed, aborted,
  interrupted).
- **Run state additions:** `title` (the request, then the plan's PR title) and `roles` (per-role status,
  agent, model, calls, timings, latest transcript), recorded around every agent call.
- **Actions** run the `factory` CLI in the repository with direct arguments (no shell): approve, revise,
  abort, resume, run. Protection: Host must be local (DNS rebinding), POSTs need a per-process token
  embedded in the page (CSRF), WebSocket is same-origin only, file reads are limited to a run's artifacts and logs.

