package config

// DefaultYAML holds the built-in defaults (lowest-precedence layer).
const DefaultYAML = `
roles:
  spec:        { agent: claude, model: claude-opus-5-5,   effort: high }
  planner:     { agent: claude, model: claude-opus-5-5,   effort: high }
  implementer: { agent: claude, model: claude-sonnet-5-5, effort: medium }
  tester:      { agent: claude, model: claude-sonnet-5-5, effort: medium }
  reviewer:    { agent: claude, model: claude-opus-5-5,   effort: high }
  security:    { agent: claude, model: claude-opus-5-5,   effort: high, enabled: true }
  docs:        { agent: claude, model: claude-haiku-5-5,  effort: low,  enabled: true }

agents:
  claude: { type: claude }
  codex:  { type: codex }

pipeline:
  gates: [plan, pre_pr]
  max_fix_iterations: 3
  max_parallel_tasks: 3

budget:
  max_tokens: 1000000

github:
  draft_pr: false
`

// RepoTemplate is what "factory init" writes to .factory/config.yaml.
const RepoTemplate = `# Software factory configuration for this repository.
# Precedence: built-in defaults < ~/.config/factory/config.yaml < this file < --set flags.
# Run "factory config" to see the effective configuration.

roles:
# Every enabled role needs an exact model version (aliases like "opus" are rejected)
# and may set a reasoning level with effort:
#   claude: low | medium | high | xhigh | max
#   codex:  none | minimal | low | medium | high | xhigh
#   cli:    any value, passed to the command through {effort}
  spec:        { agent: claude, model: claude-opus-5-5,   effort: high }
  planner:     { agent: claude, model: claude-opus-5-5,   effort: high }
  implementer: { agent: claude, model: claude-sonnet-5-5, effort: medium }
  tester:      { agent: claude, model: claude-sonnet-5-5, effort: medium }
  reviewer:    { agent: claude, model: claude-opus-5-5,   effort: high }
  security:    { agent: claude, model: claude-opus-5-5,   effort: high, enabled: true }
  docs:        { agent: claude, model: claude-haiku-5-5,  effort: low,  enabled: true }

# Built-in agents: claude, codex. Add any other CLI with a command template:
# agents:
#   aider:
#     type: cli
#     agentic: true
#     cmd: ["aider", "--model", "{model}", "--reasoning-effort", "{effort}", "--message-file", "{prompt_file}", "--yes"]
#     output: stdout        # or "file": the agent writes its answer to {output_file}
#   claude:
#     permission_mode: auto # claude permission mode for code-writing roles
#   codex:
#     sandbox: workspace-write

pipeline:
  gates: [plan, pre_pr]     # pause for approval after the plan and before the PR
  max_fix_iterations: 3     # automatic review/test fix attempts before pausing
  max_parallel_tasks: 3

budget:
  max_tokens: 1000000       # per run; reaching it pauses the run (0 = no cap)

# Build/test commands are auto-detected; uncomment to override.
commands:
%s
github:
  # base_branch: main       # default: origin's default branch, else the current branch
  draft_pr: false
`
