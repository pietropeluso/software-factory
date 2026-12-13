package config

// DefaultYAML holds the built-in defaults (lowest-precedence layer).
const DefaultYAML = `
roles:
  spec:        { agent: claude, model: opus }
  planner:     { agent: claude, model: opus }
  implementer: { agent: claude, model: sonnet }
  tester:      { agent: claude, model: sonnet }
  reviewer:    { agent: claude, model: opus }
  security:    { agent: claude, model: opus,  enabled: true }
  docs:        { agent: claude, model: haiku, enabled: true }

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
  spec:        { agent: claude, model: opus }
  planner:     { agent: claude, model: opus }
  implementer: { agent: claude, model: sonnet }
  tester:      { agent: claude, model: sonnet }
  reviewer:    { agent: claude, model: opus }
  security:    { agent: claude, model: opus,  enabled: true }
  docs:        { agent: claude, model: haiku, enabled: true }

# Built-in agents: claude, codex. Add any other CLI with a command template:
# agents:
#   aider:
#     type: cli
#     agentic: true
#     cmd: ["aider", "--model", "{model}", "--message-file", "{prompt_file}", "--yes"]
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
