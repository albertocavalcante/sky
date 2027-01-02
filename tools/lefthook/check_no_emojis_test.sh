#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "$0")/../.." && pwd)
script="$here/tools/lefthook/check-no-emojis.sh"

# 1. Verify today's working tree passes.
(cd "$here" && bash "$script" --tree)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
while IFS= read -r variable; do unset "$variable"; done < <(git rev-parse --local-env-vars)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_CONFIG_NOSYSTEM=1

cd "$tmp"
git init -q
git config user.name "Test User"
git config user.email "test@example.com"

# 2. Clean ASCII/Unicode symbols stay allowed in production code.
mkdir -p internal/pkg docs
cat >internal/pkg/ok.go <<'EOF'
package pkg

const (
	check = "✓ passed"
	cross = "✗ failed"
	arrow = "• item → next — done…"
	star  = "☆ ★ ⊘ ○ ● ▸ ▾ ×"
)
EOF
git add internal/pkg/ok.go
bash "$script" --staged
git commit -q -m "chore: allow clean symbols"

# 3. Emojis stay allowed in test files and docs.
printf 'package pkg\nconst sample = "😀 ✅ 🚀"\n' >internal/pkg/ok_test.go
printf '# Guide\n\n🚀 launch\n' >docs/guide.md
git add internal/pkg/ok_test.go docs/guide.md
bash "$script" --staged
git commit -q -m "test: allow emojis in tests and docs"

# 4. Literal emojis in production Go, TS, and shell files fail with file & line.
for sample in '✅' '❌' '🧪' '⚠️' '⏭️' '⏱️' '🚀'; do
  printf 'package pkg\nconst bad = "%s"\n' "$sample" >internal/pkg/bad.go
  git add internal/pkg/bad.go
  if out=$(bash "$script" --staged 2>&1); then
    echo "FAIL: expected --staged to reject literal emoji $sample" >&2
    exit 1
  fi
  if ! grep -Fq "internal/pkg/bad.go:2:" <<<"$out"; then
    echo "FAIL: expected internal/pkg/bad.go:2: in output, got: $out" >&2
    exit 1
  fi
  if ! grep -Fq "emojis are forbidden in production code" <<<"$out"; then
    echo "FAIL: missing ban message in output, got: $out" >&2
    exit 1
  fi
  git reset -q HEAD internal/pkg/bad.go
  rm -f internal/pkg/bad.go
done

# 5. Unicode-escaped emojis in production code fail too.
for esc in '\U0001F9EA' '\u2705' '\u274C' '\uFE0F' '\u{1F680}'; do
  printf 'package pkg\nconst bad = "%s"\n' "$esc" >internal/pkg/esc.go
  git add internal/pkg/esc.go
  if out=$(bash "$script" --staged 2>&1); then
    echo "FAIL: expected --staged to reject escaped emoji $esc" >&2
    exit 1
  fi
  if ! grep -Fq "internal/pkg/esc.go:2:" <<<"$out"; then
    echo "FAIL: expected internal/pkg/esc.go:2: in output, got: $out" >&2
    exit 1
  fi
  git reset -q HEAD internal/pkg/esc.go
  rm -f internal/pkg/esc.go
done

# 6. Double-escaped backslash before uXXXX is a literal string, not a Unicode escape.
printf 'package pkg\nconst ok = "\\\\u2705"\n' >internal/pkg/literal.go
git add internal/pkg/literal.go
bash "$script" --staged
git reset -q HEAD internal/pkg/literal.go
rm -f internal/pkg/literal.go

echo "check-no-emojis tests passed"
