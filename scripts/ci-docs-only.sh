#!/usr/bin/env bash
# Is this change documentation only? Reads changed paths on stdin, one per
# line, and prints `true` or `false`. lint-test in .github/workflows/lint.yml
# uses the answer to skip build, lint, tests, the database and e2e.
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
        */migrations/* | */tests/* | */testdata/*) echo false; exit 0 ;;
        docs/* | *.md) ;;
        *) echo false; exit 0 ;;
    esac
done

echo "$any"
