#!/usr/bin/env bash
# Usage: bash check-snapshot-lint.sh [build flags] PACKAGE
# Run from the selected checkout, with the tags and platform of the build.
# An older checkout may ignore the tag and still link the check runner.
set -euo pipefail

# Capture the list so grep cannot close the pipe while Go is still writing.
deps=$(go list -deps "$@")
if grep -Fxq 'github.com/albertocavalcante/sky/internal/starlark/linter/starcheck' <<<"$deps"; then
  echo 'Snapshot refused: executable lint checks are linked' >&2
  exit 1
fi
