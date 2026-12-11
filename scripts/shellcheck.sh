#!/usr/bin/env bash
# So extensionless host scripts count too.
# find, not git: CI's container checkout has no git, and it belongs to another uid.
# .claude holds other worktrees of this repo.
set -euo pipefail
cd "$(dirname "$0")/.."

scripts=()
while IFS= read -r -d '' f; do
	first=
	IFS= read -r -n 128 first <"$f" || true
	if [[ $first =~ ^\#!.*[/\ ](ba)?sh(\ |$) ]]; then
		scripts+=("$f")
	fi
done < <(find . \( -name .git -o -name .claude \) -prune -o -type f ! -name '*.tmpl' -print0)
shellcheck "${scripts[@]}"
