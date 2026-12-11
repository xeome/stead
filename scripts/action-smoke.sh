#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
registry=stead-action-smoke-$$
made=$tmp/made
tags=()
cleanup() {
	podman rm -f "$registry" >/dev/null 2>&1 || true
	[ ${#tags[@]} -eq 0 ] || podman rmi --ignore "${tags[@]}" >/dev/null 2>&1 || true
	[ ! -s "$made" ] || tac "$made" | xargs -r podman rmi --ignore >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
	echo "action-smoke: $*" >&2
	exit 1
}

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
export GIT_AUTHOR_NAME=smoke GIT_AUTHOR_EMAIL=smoke@example.com
export GIT_COMMITTER_NAME=smoke GIT_COMMITTER_EMAIL=smoke@example.com

# The variable picks actionlint 1.7.12 where mise provides it, and does nothing elsewhere.
go build -o "$tmp/stead" ./cmd/stead
mkdir "$tmp/init"
HOME=$tmp/home XDG_CONFIG_HOME='' SOPS_AGE_KEY_FILE='' "$tmp/stead" init "$tmp/init" >/dev/null
MISE_ACTIONLINT_VERSION=1.7.12 actionlint "$tmp/init/.github/workflows/build.yml" "$tmp/init/.github/workflows/scan.yml" || fail "actionlint failed on the workflows stead init writes"
echo "action-smoke: ok, actionlint"

# The action folder has no .git, as on GitHub.
action=$tmp/action
mkdir "$action"
git ls-files -z -co --exclude-standard | tar --null --ignore-failed-read -T - -cf - | tar -xf - -C "$action"
sed -i 's/^var version = ".*"$/var version = "9.9.9"/' "$action/cmd/stead/main.go"
grep -qx 'var version = "9.9.9"' "$action/cmd/stead/main.go" || fail "cannot set the version in the copy"

podman run -d --rm --name "$registry" -p 127.0.0.1::5000 docker.io/library/registry:2 >/dev/null
addr=$(podman port "$registry" 5000/tcp)
app=$addr/app:1
pushed=
for _ in $(seq 20); do
	if podman push -q --tls-verify=false docker.io/library/registry:2 "$app" 2>/dev/null; then
		pushed=1
		break
	fi
	sleep 0.5
done
[ -n "$pushed" ] || fail "cannot push the app image to $addr"
printf '[[registry]]\nlocation = "%s"\ninsecure = true\n' "$addr" >"$tmp/registries.conf"
export CONTAINERS_REGISTRIES_CONF=$tmp/registries.conf
one=$addr/stead/app:one
tags=("localhost/stead/app:shared" "localhost/stead/other:shared" "$one" "$addr/stead/app:two")

# Two images, so the action reads more than one image.yml. Host two's unit fails its build.
repo=$tmp/repo
mkdir -p "$repo"/layers/base/rootfs/etc "$repo"/images/{app/apps,other} "$repo"/hosts/one "$repo"/hosts/two/rootfs/etc/systemd/system
echo "version: 0.1.0" >"$repo/stead.yml"
echo "Smoke." >"$repo/layers/base/rootfs/etc/motd"
printf 'address: %s/stead/app\nfedora: 44\nregistry: public\nimports:\n  - base\n' "$addr" >"$repo/images/app/image.yml"
printf 'address: %s/stead/other\nfedora: 44\nregistry: public\nimports:\n  - base\n' "$addr" >"$repo/images/other/image.yml"
printf 'image: %s\nmemory: 64M\nport: 5000\nhost_port: 8000\n' "$app" >"$repo/images/app/apps/web.yml"
printf 'image: app\nhostname: one.example.com\ntest_host: true\n' >"$repo/hosts/one/host.yml"
printf 'image: app\nhostname: two.example.com\n' >"$repo/hosts/two/host.yml"
printf '[Service]\nExecStart=/usr/bin/true\nBogus=1\n' >"$repo/hosts/two/rootfs/etc/systemd/system/bad.service"
git -C "$repo" init -q -b main
git -C "$repo" add -A
git -C "$repo" commit -q -m smoke
git clone -q --bare "$repo" "$tmp/origin.git"
git -C "$repo" remote add origin "$tmp/origin.git"

export RUNNER_TEMP=$tmp/runner STEAD_USERNAME=smoke STEAD_PASSWORD=smoke
mkdir "$RUNNER_TEMP"
act() {
	local code=0
	(cd "$1" && "$action/scripts/action.sh") >"$tmp/log" 2>&1 || code=$?
	sed -n 's/^--> \([0-9a-f]\{12\}\)$/\1/p' "$tmp/log" >>"$made"
	return $code
}

if act "$repo"; then
	fail "the action passed with stead.yml version 0.1.0 and stead 9.9.9"
fi
grep -qF "stead.yml:1: version: 0.1.0 does not match stead 9.9.9" "$tmp/log" || { tail -n 20 "$tmp/log" >&2; fail "the check did not name the version mismatch"; }
echo "action-smoke: ok, a version mismatch fails"

sed -i 's/^version: .*/version: 9.9.9/' "$repo/stead.yml"
git -C "$repo" commit -q -am "version 9.9.9"
git -C "$repo" push -q origin main
start=$SECONDS
if act "$repo"; then
	fail "the action passed, and host two's build fails"
fi
skopeo inspect --tls-verify=false "docker://$one" >/dev/null || { tail -n 40 "$tmp/log" >&2; fail "host one was not pushed after host two's build failed"; }
! skopeo inspect --tls-verify=false "docker://$addr/stead/app:two" >/dev/null 2>&1 || fail "host two was pushed"
labels=$(podman image inspect --format '{{index .Labels "stead.cli.revision"}} {{index .Labels "stead.cli.modified"}}' "$one")
[ "$labels" = "v9.9.9 false" ] || fail "host one has the CLI labels $labels; want v9.9.9 false"
echo "action-smoke: ok, a failed host build still pushes the other host, in $((SECONDS - start)) s"

stub() {
	echo "$1" >"$tmp/grype.json"
	# shellcheck disable=SC2016 # $1 is the stub's own argument
	printf '#!/bin/sh\necho "$1" >>%q\ncat %q\n' "$tmp/scanned" "$tmp/grype.json" >"$tmp/grype"
	chmod +x "$tmp/grype"
	rm -f "$tmp/scanned"
}
scan() {
	(cd "$1" && STEAD_SCAN=true STEAD_GRYPE=${2:-} "$action/scripts/action.sh") >"$tmp/log" 2>&1
}

stub '{"matches":[{"vulnerability":{"id":"GHSA-jfh8-c2jp-5v3q","knownExploited":[{"cve":"CVE-2021-44228"}]},"artifact":{"name":"log4j-core","version":"2.14.1"}}]}'
if scan "$repo" "$tmp/grype"; then
	fail "the scan passed on a known-exploited match"
fi
grep -qF "CVE-2021-44228 log4j-core 2.14.1" "$tmp/log" || fail "the scan did not name the match: $(cat "$tmp/log")"
grep -qxF "image other has no hosts: not scanned" "$tmp/log" || fail "the scan did not skip image other: $(cat "$tmp/log")"
[ "$(cat "$tmp/scanned")" = "registry:$one"$'\n'"registry:$(skopeo inspect --tls-verify=false --format '{{.Name}}@{{.Digest}}' "docker://$app")" ] ||
	fail "grype scanned $(cat "$tmp/scanned"); want host one and its app image"
echo "action-smoke: ok, a known-exploited match fails the scan"

stub '{"matches":[{"vulnerability":{"id":"CVE-2020-0001","knownExploited":null},"artifact":{"name":"zlib","version":"1.0"}}]}'
scan "$repo" "$tmp/grype" || fail "the scan failed with no known-exploited match: $(cat "$tmp/log")"
echo "action-smoke: ok, a scan with no known-exploited match passes"

mkdir -p "$tmp/empty/images/x"
printf 'address: %s/stead/x\n' "$addr" >"$tmp/empty/images/x/image.yml"
scan "$tmp/empty" || fail "the scan of a repo with no hosts failed: $(cat "$tmp/log")"
grype=$(find "$RUNNER_TEMP" -name grype -type f)
[ -x "$grype" ] || fail "the action did not install grype"
cat >"$tmp/log4j.json" <<'EOF'
{"bomFormat":"CycloneDX","specVersion":"1.4","version":1,"components":[{"type":"library","group":"org.apache.logging.log4j","name":"log4j-core","version":"2.14.1","purl":"pkg:maven/org.apache.logging.log4j/log4j-core@2.14.1"}]}
EOF
printf '#!/bin/sh\nexec %q sbom:%q -o json\n' "$grype" "$tmp/log4j.json" >"$tmp/grype"
if scan "$repo" "$tmp/grype"; then
	fail "the pinned grype found no known-exploited match in log4j-core 2.14.1: $(cat "$tmp/log")"
fi
# grype names CVE-2021-44228 in a Maven package by its GitHub advisory, and the action prints the CVE.
grep -qF "CVE-2021-44228 log4j-core 2.14.1" "$tmp/log" || fail "the pinned grype did not report CVE-2021-44228 as known-exploited: $(cat "$tmp/log")"
echo "action-smoke: ok, the pinned grype reports CVE-2021-44228 as known-exploited"
echo "action-smoke: passed"
