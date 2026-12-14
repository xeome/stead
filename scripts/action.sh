#!/usr/bin/env bash
# STEAD_GRYPE names a grype to run in place of the pinned one, for tests.
set -euo pipefail
# Bash runs a signal's action only after the running command ends, and with no
# trap it then goes on: a run cancelled during stead build would still push.
trap 'exit 130' INT TERM

src=$(cd "$(dirname "$0")/.." && pwd)
tmp=${RUNNER_TEMP:-$(mktemp -d)}
# The login token stays in the job's temp folder, which the runner empties.
export REGISTRY_AUTH_FILE=$tmp/auth.json

fail() {
	echo "stead action: $*" >&2
	exit 1
}

case ${STEAD_SCAN:-false} in
true | false) ;;
*) fail "scan: want true or false, got $STEAD_SCAN" ;;
esac
if [ "${STEAD_SCAN:-false}" = true ] && [ -n "${STEAD_TEST:-}" ]; then
	fail "test: not used with scan: true"
fi

registry() {
	local first=${1%%/*}
	case $first in
	*.* | *:* | localhost) echo "$first" ;;
	*) echo docker.io ;;
	esac
}

bin=$tmp/stead
# The CLI is built outside the checkout, which must stay clean for stead push.
(cd "$src" && go build -o "$bin" ./cmd/stead)

# A schedule, and a manual run started on the default branch, check out the
# default branch, so move to the tip of the release branch, which stead push
# compares against, before reading any file.
if [ "${GITHUB_EVENT_NAME:-}" = schedule ] ||
	{ [ "${GITHUB_EVENT_NAME:-}" = workflow_dispatch ] && [ "${GITHUB_REF_NAME:-}" = "${STEAD_DEFAULT_BRANCH:-}" ]; }; then
	tip=$("$bin" release-tip)
	git checkout -q --detach "$tip"
fi

# One yq call per file, because a yq given several files may print --- between them.
declare -A address
hosts=()
for f in images/*/image.yml; do
	[ -e "$f" ] || continue
	i=${f#images/}
	address[${i%/image.yml}]=$(yq -r '.address' "$f")
done
for f in hosts/*/host.yml; do
	[ -e "$f" ] || continue
	h=${f#hosts/}
	hosts+=("${h%/host.yml} $(yq -r '.image' "$f")")
done

registries=$(for a in "${address[@]}"; do registry "$a"; done | sort -u)
login() {
	[ "$(wc -w <<<"$registries")" -le 1 ] || fail "the images name more than one registry: ${registries//$'\n'/ }"
	if [ -n "$registries" ]; then
		printf '%s' "$STEAD_PASSWORD" | podman login --username "$STEAD_USERNAME" --password-stdin "$registries"
	fi
}

if [ "${STEAD_SCAN:-false}" != true ]; then
	v=$("$bin" version | head -n 1)
	case $v in
	*-dev) echo "stead $v is a -dev build from a SHA pin: push refuses non-test hosts" ;;
	esac
	if [ -n "${STEAD_TEST:-}" ]; then
		bash -e -c "$STEAD_TEST" || fail "test failed: nothing built or pushed"
	fi
	"$bin" check
	login
	built=0 pushed=0
	"$bin" build || built=$?
	"$bin" push || pushed=$?
	if [ "$built" -ne 0 ] || [ "$pushed" -ne 0 ]; then
		exit 1
	fi
	exit 0
fi

login
# grype does not read podman's login.
export GRYPE_REGISTRY_AUTH_AUTHORITY=$registries GRYPE_REGISTRY_AUTH_USERNAME=$STEAD_USERNAME GRYPE_REGISTRY_AUTH_PASSWORD=$STEAD_PASSWORD
grype=${STEAD_GRYPE:-}
if [ -z "$grype" ]; then
	grype=$tmp/grype-0.122.1/grype
	tarball=$tmp/grype_0.122.1_linux_amd64.tar.gz
	[ -e "$tarball" ] || curl -fsSLo "$tarball" https://github.com/anchore/grype/releases/download/v0.122.1/grype_0.122.1_linux_amd64.tar.gz
	echo "f1ba7e2917ee1395618de20a98da0aa7c0fb1788927797651047c50502a37538  $tarball" | sha256sum -c --quiet -
	mkdir -p "${grype%/grype}"
	tar -xzf "$tarball" -C "${grype%/grype}" grype
fi

code=0
scan() {
	local out
	if ! out=$("$grype" "registry:$1" -o json); then
		echo "stead action: $1: grype failed" >&2
		code=1
		return
	fi
	# A Maven match's id is its GitHub advisory.
	local kev
	kev=$(jq -r '.matches[] | . as $m | (.vulnerability.knownExploited // [])[] | "\(.cve) \($m.artifact.name) \($m.artifact.version)"' <<<"$out") || {
		echo "stead action: $1: cannot read grype's output" >&2
		code=1
		return
	}
	if [ -n "$kev" ]; then
		echo "$1: known-exploited:"
		# shellcheck disable=SC2001 # a prefix on every line, which no parameter expansion gives
		echo "$kev" | sed 's/^/  /'
		code=1
	fi
}

for i in $(printf '%s\n' "${!address[@]}" | sort); do
	first=$(printf '%s\n' "${hosts[@]}" | awk -v i="$i" '$2 == i { print $1 }' | sort | head -n 1)
	if [ -z "$first" ]; then
		echo "image $i has no hosts: not scanned"
		continue
	fi
	ref=${address[$i]}:$first
	# A host layer adds only files, so the first host stands for the image.
	if ! podman pull -q "$ref" >/dev/null ||
		! apps=$(podman run --rm --network=none --entrypoint sh "$ref" -c 'for f in /usr/lib/bootc/bound-images.d/*; do [ ! -e "$f" ] || cat "$f"; done' | sed -n 's/^Image=//p'); then
		echo "stead action: $ref: cannot read its bound images" >&2
		code=1
		continue
	fi
	scan "$ref"
	for a in $apps; do
		scan "$a"
	done
done
exit $code
