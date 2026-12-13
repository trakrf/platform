#!/usr/bin/env bash
# Tests for scripts/ci-docs-only.sh — the classifier lint-test uses to decide
# whether a pull request is documentation only and can skip the heavy steps.
#
# The direction that matters is the false "docs-only": a PR that changes a file
# something reads, waved through without the checks that read it. So most of
# the cases below are files that look like documentation and are not.
#
# Run: just test-ci-docs-only
set -uo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
classify="$repo_root/scripts/ci-docs-only.sh"

pass=0
fail=0

# expect <true|false> <description> <changed file>...
expect() {
    local want=$1 name=$2
    shift 2
    local got
    got=$(printf '%s\n' "$@" | "$classify")
    if [[ "$got" == "$want" ]]; then
        pass=$((pass + 1))
    else
        echo "FAIL: $name — want $want, got '$got'" >&2
        fail=$((fail + 1))
    fi
}

# --- documentation: skip ------------------------------------------------------
expect true  'a runbook'                     docs/runbooks/soak-bench.md
expect true  'an ADR'                        docs/adr/0022-e2e-gate.md
expect true  'a runbook image'               docs/runbooks/img/arm-b.png
expect true  'a nested README'               backend/README.md
expect true  'a worker design note'          frontend/src/worker/docs/ARCHITECTURE.md
expect true  'several docs together'         docs/runbooks/a.md mqtt-rpc/README.md
expect true  'AGENTS.md'                     AGENTS.md

# --- code, or mixed: run everything ------------------------------------------
expect false 'a Go file'                     backend/main.go
expect false 'docs plus code'                docs/runbooks/a.md frontend/src/App.tsx
expect false 'the workflow itself'           .github/workflows/lint.yml
expect false 'no files at all'
expect false 'a blank line only'             ''

# --- looks like docs, is read by something: run everything -------------------
expect false 'CHANGELOG.md (changelog gate)'            CHANGELOG.md
expect false 'CONTRIBUTING.md (check-contributing)'     CONTRIBUTING.md
expect false 'root README.md (test-bootstrap)'          README.md
expect false 'root CLAUDE.md (test-bootstrap)'          CLAUDE.md
expect false 'docs/ble-hardware-access.md (config test)' docs/ble-hardware-access.md
expect false 'the committed public spec'                docs/api/openapi.public.yaml
expect false 'codegen smoke sources'                    docs/codegen/typescript/smoke-test.ts
expect false 'a migrations README'                      backend/migrations/README.md
expect false 'a markdown file under a test dir'         frontend/tests/data/README.md
expect false 'a file merely named like docs'            backend/docs/swagger.json
expect false 'a root tests/ file'                       tests/notes.md
expect false 'a singular test/ dir at the root'         test/acceptance/cs463-replay/README.md
expect false 'a nested singular test/ dir'              database/test/fixtures/expected.md

# --- through git: what lint-test actually runs --------------------------------
# A code file moved into docs/ must not classify as docs-only. With rename
# detection on, git diff lists only the new path.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git_t() { git -C "$tmp" -c user.name=t -c user.email=t@t -c commit.gpgsign=false "$@" > /dev/null; }
git_t init -q
mkdir -p "$tmp/backend" "$tmp/docs"
printf 'package foo\n\nfunc Bar() {}\n' > "$tmp/backend/bar.go"
echo '# notes' > "$tmp/docs/a.md"
git_t add -A && git_t commit -qm base

# expect_git <true|false> <description>: classify HEAD~1..HEAD of $tmp
expect_git() {
    local want=$1 name=$2 got
    got=$(cd "$tmp" && "$classify" HEAD~1 HEAD 2> /dev/null)
    if [[ "$got" == "$want" ]]; then
        pass=$((pass + 1))
    else
        echo "FAIL: $name — want $want, got '$got'" >&2
        fail=$((fail + 1))
    fi
}

echo 'more' >> "$tmp/docs/a.md"
git_t commit -qam 'docs edit'
expect_git true  'a docs edit, through git'

git_t mv backend/bar.go docs/bar.md
git_t commit -qm 'move code into docs'
expect_git false 'a code file renamed into docs/'

got=$(cd "$tmp" && "$classify" no-such-ref HEAD 2> /dev/null)
if [[ "$got" == false ]]; then pass=$((pass + 1)); else
    echo "FAIL: a failed diff — want false, got '$got'" >&2; fail=$((fail + 1)); fi

echo "ci-docs-only: $pass passed, $fail failed"
[[ $fail -eq 0 ]]
