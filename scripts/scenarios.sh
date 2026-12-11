#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

titles=$(grep -rh '^#### Scenario:' openspec/specs | sed 's/^#### Scenario: *//')
missing=0
while IFS= read -r t; do
	if ! git grep -qF --untracked -e "\"$t\"" -- '*_test.go' '.github/workflows/*'; then
		echo "scenarios.sh: no test for scenario: $t" >&2
		missing=1
	fi
done <<<"$titles"
exit $missing
