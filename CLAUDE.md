@AGENTS.md

## Claude Code notes

- A PostToolUse hook runs `gofmt -w` on every `.go` file you write or edit.
- Orchestration: the main session plans and reviews; implementation tasks go to
  subagents (one plan task per subagent, Sonnet for coding, a fresh reviewer per task).
- Subagents: read `AGENTS.md` and your task in the plan before coding.
