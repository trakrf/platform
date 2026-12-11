#!/usr/bin/env bash
# Is this change documentation only? Prints `true` or `false`. lint-test in
# .github/workflows/lint.yml uses the answer to skip build, lint, tests, the
# database and e2e.
#
#   ci-docs-only.sh BASE HEAD   classify `git diff BASE HEAD`, listing the
#                               changed paths on stderr
#   ci-docs-only.sh             classify paths read from stdin, one per line
#
# The diff is taken with --no-renames. With rename detection on, a code file
# moved into docs/ or renamed to .md shows only its new path, and a PR that
# deletes code would classify as docs-only. A failed diff prints `false`.
#
# The decision is made inside lint-test rather than with a `paths-ignore`
# trigger because lint-test is a required check on main: a workflow that never
# starts never reports, and the PR stays blocked.
#
# Keep the list tight. A file that code embeds or a check reads is not
# documentation, however it is named — the exclusions below are each read by
# something that runs in lint-test. When you make a check read another doc, add
# it here and to scripts/test-ci-docs-only.sh.
set -euo pipefail

if [[ $# -eq 2 ]]; then
    if ! paths=$(git diff --no-renames --name-only "$1" "$2"); then
        echo false
        exit 0
    fi
    printf '%s\n' "$paths" >&2
    printf '%s\n' "$paths" | "$0"
    exit 0
elif [[ $# -ne 0 ]]; then
    echo "usage: $0 [BASE HEAD]" >&2
    exit 2
fi

any=false
while IFS= read -r path; do
    [[ -n "$path" ]] || continue
    any=true

    case "$path" in
        # Read by checks in lint-test.
        CHANGELOG.md | CONTRIBUTING.md | README.md | CLAUDE.md) echo false; exit 0 ;;
        docs/ble-hardware-access.md) echo false; exit 0 ;;
        # Spec and codegen inputs, not prose.
        docs/api/* | docs/codegen/*) echo false; exit 0 ;;
        # Beside code that reads its directory.
        */migrations/* | tests/* | */tests/* | test/* | */test/* | */testdata/*) echo false; exit 0 ;;
        docs/* | *.md) ;;
        *) echo false; exit 0 ;;
    esac
done

echo "$any"
