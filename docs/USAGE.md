# Installing and using `factory`

This guide covers how to install the `factory` binary, set it up in a repository, and use it
from a terminal, from Claude Code (CLI or desktop app), from Codex, and from the web dashboard.

- [1. Prerequisites](#1-prerequisites)
- [2. Install](#2-install)
- [3. Set up a repository](#3-set-up-a-repository)
- [4. Use it from a terminal](#4-use-it-from-a-terminal)
- [5. Use it from Claude Code](#5-use-it-from-claude-code)
- [6. Use it from Codex](#6-use-it-from-codex)
- [7. Dashboard (web)](#7-dashboard-web)
- [8. Gates: approve, revise, abort](#8-gates-approve-revise-abort)
- [9. Choosing agents and models](#9-choosing-agents-and-models)
- [10. Troubleshooting](#10-troubleshooting)

---

## 1. Prerequisites

| Tool | Why | Check |
|---|---|---|
| Go 1.21+ | to build `factory` | `go version` |
| git | worktrees and branches | `git --version` |
| GitHub CLI `gh`, logged in | `--issue` input and opening PRs | `gh auth status` |
| Claude Code CLI, logged in | default agent for every role | `claude -p "say ok"` |
| Codex CLI (optional) | if you assign roles to `codex` | `codex exec "say ok"` |

The agent CLIs must work on their own from a terminal: `factory` runs them headless.

---

## 2. Install

Clone the repository and install from its folder:

```bash
git clone https://github.com/<owner>/swf.git   # replace <owner> with the GitHub account hosting this repo
cd swf
make install
```

This does three things:

1. builds the binary: `go build -o bin/factory ./cmd/factory` → `bin/factory`
2. creates `~/.local/bin` if it does not exist
3. copies `bin/factory` to `~/.local/bin/factory`

Check it:

```bash
which factory      # → ~/.local/bin/factory (shown as an absolute path)
factory version    # → factory 0.1.0
```

### Manual install, or a different location

```bash
cd swf                                          # the cloned repository
go build -o bin/factory ./cmd/factory
cp bin/factory ~/.local/bin/factory
```

Install elsewhere, e.g. `/usr/local/bin`:

```bash
make install PREFIX=/usr/local
```

If `which factory` finds nothing, the install folder is not on your `PATH`. Add it to your shell profile (`~/.zshrc`, `~/.bashrc`, ...):

```bash
export PATH="$HOME/.local/bin:$PATH"
```

### Update after changing the code

Run `git pull` and `make install` again in the cloned folder. Runs already in progress keep using the old binary until they finish.

### Uninstall

```bash
rm ~/.local/bin/factory
```

---

## 3. Set up a repository

`factory run` works in any git repository with at least one commit, even without setup.
Running `init` once per repository adds a config file you can edit and the `/factory` command
for Claude Code and Codex:

```bash
cd /path/to/your-repo
factory init
```

| What it writes | Purpose | Commit it? |
|---|---|---|
| `.factory/config.yaml` | role → agent/model mapping, gates, budget, build/test commands | yes |
| `.gitignore` lines `.factory/runs/` and `.factory/worktrees/` | keep run data out of git | yes |
| `.claude/commands/factory.md` | the `/factory` command in Claude Code, for this repo | yes, if your team uses it |
| `~/.codex/prompts/factory.md` | the factory command in Codex, for all repos (user-level) | n/a |

Options:

```bash
factory init --no-codex     # skip the Codex command file
factory init --no-claude    # skip the Claude Code command file
factory init --prompts      # also copy the role prompts to .factory/prompts/ to customize them
factory init --force        # overwrite existing files written by a previous init
```

Existing files are never overwritten unless you pass `--force`.

---

## 4. Use it from a terminal

```bash
cd /path/to/your-repo

# Start a run (returns immediately; the work happens in the background)
factory run "add rate limiting to the public API"
factory run --issue 123                     # from a GitHub issue
factory run --spec docs/feature.md          # from a markdown spec
factory run "..." --set implementer=claude:claude-opus-5-5@high   # one-off agent/model/effort change

# Follow it
factory wait            # blocks until a gate, the end, or 8 minutes (--max 20m to change)
factory status          # all runs in this repo
factory status <id>     # one run, with its recent log lines
factory logs <id>       # list the run's artifacts and agent transcripts
factory logs <id> spec  # print a transcript (name or part of it; "worker" = pipeline log)

# At a gate
factory approve
factory revise "split the migration into its own task"
factory abort

# After a crash, a failure you fixed, or the machine going to sleep
factory resume
```

- Run ids can be shortened to a unique prefix. With no id, the latest run is used.
- `--foreground` on `run`, `approve`, `revise` or `resume` runs in the current terminal instead of
  the background, which is handy for watching the log live.
- Everything happens in `.factory/worktrees/<id>` on the branch `factory/<id>`. Your own checkout
  is never touched, so you can keep working while a run is in progress.
- Run artifacts (request, spec, plan, test output, reviews, PR body) are in `.factory/runs/<id>/`.

---

## 5. Use it from Claude Code

Works the same in the Claude Code **CLI** (terminal) and the **Claude desktop app** (Code tab),
because both read the same command files.

1. Make sure `factory` is installed and on your `PATH` (section 2).
2. Run `factory init` in the repository (section 3). It creates `.claude/commands/factory.md`.
3. Open a **new** Claude Code session in that repository, so the new command is picked up.
4. Type `/factory` followed by the same arguments as the terminal command:

```
/factory run "add rate limiting to the public API"
/factory run --issue 123
/factory run --spec docs/feature.md
/factory status
/factory approve
/factory revise "use the existing Redis client instead of a new one"
/factory abort
/factory resume
```

What happens:

- Claude runs `factory` in its shell. The pipeline starts in the background, and Claude calls
  `factory wait` in a loop, giving you a short progress update every few minutes.
- At a gate, Claude reads the spec and plan (or the PR description and diff), summarizes them,
  and asks you to **approve, revise or abort**. It is instructed never to choose for you.
- When the run finishes, Claude shows the pull request link.
- You can also just ask in plain words ("what's the factory doing?", "approve the plan"), and
  Claude will run the matching `factory` command.

Notes:

- The command exists only in repositories where you ran `factory init`. In other repositories you
  can still ask Claude to run `factory run "..."` in the shell, or copy
  `.claude/commands/factory.md` into `~/.claude/commands/` to make `/factory` available everywhere.
- The command file allows Claude to run `factory`, `git -C` and read files without asking each time.
  Edit its `allowed-tools` line if you want to be prompted.
- Agents started by the factory don't inherit the Claude Code session's environment, so they behave
  exactly as if you had started them from a terminal.

---

## 6. Use it from Codex

1. Make sure `factory` is installed and on your `PATH` (section 2).
2. Run `factory init` in any repository. It creates `~/.codex/prompts/factory.md`, which is
   user-level and works in every repository. (If you set `CODEX_HOME`, it goes there instead.)
3. Start a new Codex session in the repository and invoke the prompt. Depending on your Codex
   version it appears as `/factory` or as `/prompts:factory`; type `/` to see the list.

```
/prompts:factory run "add rate limiting to the public API"
/prompts:factory approve
```

The behaviour is the same as in Claude Code: Codex runs `factory`, waits, summarizes at gates and
asks for your decision. Codex may ask permission before running shell commands, depending on your
Codex approval settings.

Not yet verified: whether the Codex desktop app and IDE extension show prompts from
`~/.codex/prompts/`. In any Codex surface you can also simply ask it to run `factory run "..."`.

**Codex as an agent** (as opposed to Codex as the host you type in) is a separate setting: see
section 9. You can type `/factory` in Claude Code and have Codex do the implementation, or the
other way round.

---

## 7. Dashboard (web)

A live kanban board of every factory run across all your repositories, served on your own machine.

```bash
factory dashboard start --open        # start the background server and open http://127.0.0.1:7788
factory dashboard status              # is it running, and where
factory dashboard open                # open it in the browser again
factory dashboard stop                # stop it
factory dashboard start --port 8080   # use another port
```

The server keeps running after you close the terminal, until `factory dashboard stop` or a reboot.
Its log is `~/.config/factory/dashboard.log`. `factory dashboard serve` runs it in the foreground instead.

**What it shows**

- One **swimlane per repository**, collapsible, with counts of runs that need you and runs in progress.
- Columns: **Needs you** (first, highlighted) → **Spec & plan** → **Coding** → **Testing** → **Review** →
  **Opening PR** → **PR open** → **Merged** → **Failed / stopped**. A card moves to **Merged** once
  `gh` reports its pull request merged (checked in the background every 2 minutes).
- Each card: the run's title, what is happening right now (e.g. "implementer working on t2, t3",
  "Approve the plan"), tasks done, automatic fix rounds, tokens and last update.
- Updates arrive live over a WebSocket: no need to reload. Runs finished more than 7 days ago are
  hidden unless you tick "Show runs finished more than 7 days ago".

**Click a card** to open its detail panel:

- the pause it is waiting on, with **Approve**, **Revise with feedback** and **Abort** buttons, or
  **Resume** for failed and interrupted runs;
- a progress bar (Spec, Plan, Code, Test, Review, Docs, PR);
- every task with its status (pending, coding, merged, conflict), files and dependencies;
- every role with its agent, model and effort, status (not started, running, done, failed, disabled),
  number of calls, and a link to its latest transcript;
- non-blocking review notes and unresolved findings;
- the documents (request, spec, plan, test output, reviews, PR description) and all agent transcripts.

**New run** (top right) starts a run in any listed repository, from a description, a GitHub issue
number or a spec file, with optional per-run overrides such as `implementer=codex:gpt-5-codex`.

**Which repositories appear**

Repositories are added automatically when you run `factory init` or `factory run` in them. The list is
stored in `~/.config/factory/repos.yaml`. Manage it by hand with:

```bash
factory dashboard repos           # list
factory dashboard add [path]      # add (default: the current repository)
factory dashboard remove [path]   # remove from the board (its runs are untouched)
```

**Security**

The server only listens on `127.0.0.1`, so other machines cannot reach it. It refuses requests whose
`Host` is not local, and actions (approve, revise, abort, resume, new run) need a token that only the
page served by the dashboard has, so other websites you visit cannot trigger them. Actions are
performed by running the `factory` command itself in the repository.

---

## 8. Gates: approve, revise, abort

| Gate | When it pauses | `approve` | `revise "<text>"` |
|---|---|---|---|
| `plan` | spec and plan are ready | start implementation | re-run spec and plan with your feedback |
| `pre_pr` | everything passed, PR body ready | push the branch and open the PR | run a fix round with your change request |
| `fix_limit` | `max_fix_iterations` automatic fixes did not clear tests or reviews | continue anyway (open issues are listed in the PR) | new fix rounds with your guidance |
| `merge_failed` | parallel tasks conflicted and the agent could not resolve it | redo the remaining tasks one at a time | same, with your guidance |
| `budget` | `budget.max_tokens` reached | allow another `max_tokens` | not available |

`abort` stops the run and removes its worktree. The branch `factory/<id>` is kept; delete it with
`git branch -D factory/<id>` if you don't want it.

---

## 9. Choosing agents and models

Settings are layered (later wins):

1. built-in defaults: every role on Claude; `claude-opus-5-5` at effort `high` for spec, planner,
   reviewer, security; `claude-sonnet-5-5` at `medium` for implementer and tester; `claude-haiku-5-5`
   at `low` for docs; 1M token budget; 3 parallel tasks; 3 fix rounds
2. `~/.config/factory/config.yaml`: your personal defaults for all repositories
3. `<repo>/.factory/config.yaml`: this repository
4. `--set` on the command line: this run only

```bash
factory config          # show the effective settings and detected build/test commands
factory config --path   # show where the two config files live
```

Examples:

```yaml
# .factory/config.yaml
roles:
  implementer: { agent: codex, model: gpt-5-codex, effort: high }
  reviewer:    { agent: claude, model: claude-opus-5-5, effort: xhigh }
  docs:        { enabled: false }       # security and docs can be turned off
```

```bash
factory run "..." --set implementer=codex:gpt-5-codex@high --set reviewer.effort=max --set docs.enabled=false
```

**Model** must be the exact, versioned model ID (`claude-opus-5-5`, `claude-sonnet-5-5`,
`claude-haiku-5-5`, `gpt-5-codex`, ...). It is required for every enabled role, and moving aliases
such as `opus`, `sonnet`, `haiku` or `sonnet[1m]` are rejected, so a run always uses the version you
configured.

**Effort** is the reasoning level. It is optional; when omitted the agent's own default applies.

| Agent | Levels | Passed as |
|---|---|---|
| `claude` | `low`, `medium`, `high`, `xhigh`, `max` | `--effort <level>` |
| `codex` | `none`, `minimal`, `low`, `medium`, `high`, `xhigh` | `-c model_reasoning_effort="<level>"` |
| `cli` | any value | the `{effort}` placeholder in `cmd`/`args` (required if effort is set) |

When you switch a role to another agent, the old model and effort are dropped (they belong to the
old agent), so name the new model too: `--set implementer=codex:gpt-5-codex`.

Any other agent CLI can be added without recompiling; see the `agents:` section in the
generated `.factory/config.yaml` and the [README](../README.md#configure).

---

## 10. Troubleshooting

| Symptom | Fix |
|---|---|
| `command not found: factory` | `~/.local/bin` is not on `PATH` (section 2), or run `make install` again |
| `/factory` does not appear in Claude Code | run `factory init` in that repo, then start a new session |
| Run `failed` with an agent error | `factory status` shows the error; `factory logs <id> <role>` shows the transcript. Fix the cause, then `factory resume` |
| `claude: Failed to authenticate` | run `claude` in a terminal and `/login` |
| `role "x" has no model` / `is an alias, not an exact version` | set `model:` to a full versioned ID, e.g. `claude-sonnet-5-5` |
| Codex `model is not supported` | give Codex a model your account supports, e.g. `--set implementer=codex:<model>` |
| Status `interrupted` | the background worker died (crash, reboot): `factory resume` |
| PR step fails | check `gh auth status` and that `origin` points to GitHub, then `factory resume` |
| Dashboard won't start: "port in use?" | another program uses 7788: `factory dashboard start --port 8080` |
| A repository is missing from the dashboard | `factory dashboard add /path/to/repo` |
| Tests run the wrong commands | set `commands:` in `.factory/config.yaml`; `factory config` shows what is used |
