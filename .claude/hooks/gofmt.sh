#!/usr/bin/env bash
# PostToolUse hook: format Go files after the agent writes or edits them.
set -euo pipefail
file=$(jq -r '.tool_input.file_path // empty')
if [[ "$file" == *.go && -f "$file" ]]; then
  gofmt -w "$file"
fi
exit 0
