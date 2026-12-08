#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

titles=$(grep -rh '^#### Scenario:' openspec/specs | sed 's/^#### Scenario: *//')
if [ -z "$titles" ]; then
	echo "scenarios.sh: no scenarios under openspec/specs" >&2
	exit 1
fi

specs=$(openspec list --specs)
for s in repo-layout stead-yml image-yml host-yml app-format stead-check image-content; do
	if ! grep -qw -- "$s" <<<"$specs"; then
		echo "scenarios.sh: openspec list --specs does not show $s" >&2
		exit 1
	fi
done

mapfile -t tests < <(git ls-files -co --exclude-standard -- '*_test.go')
if [ ${#tests[@]} -eq 0 ]; then
	echo "scenarios.sh: no _test.go files" >&2
	exit 1
fi

missing=0
while IFS= read -r t; do
	if ! grep -qF -- "\"$t\"" "${tests[@]}"; then
		echo "scenarios.sh: no test for scenario: $t" >&2
		missing=1
	fi
done <<<"$titles"
exit $missing
