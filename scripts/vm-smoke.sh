#!/usr/bin/env bash
# Manual: it runs stead vm run with real VMs. It needs /dev/kvm, about 8 GB of
# free memory and up to 15 minutes, plus the first download of the cloud disk.
#
# The host behind a registry login has a placeholder login and a public app image.
# With these four set it has a real login and an app image that needs it:
#   STEAD_SMOKE_REGISTRY  a registry with TLS that both this machine and a VM reach
#   STEAD_SMOKE_APP       an app image in it that answers on port 5000, such as a copy of registry:2
#   STEAD_SMOKE_USER, STEAD_SMOKE_TOKEN  a login that can pull it
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
address=registry.example.com/stead-vm-smoke/app
v2=localhost/stead-vm-smoke-$$:v2
tags=("$v2" "$address:one-test" "$address:two-test" localhost/stead/vm-smoke:shared)
made=$tmp/made
run=
cleanup() {
	[ -z "$run" ] || { kill "$run" 2>/dev/null && wait "$run"; } || true
	podman rmi --ignore "${tags[@]}" >/dev/null 2>&1 || true
	# Newest first, because podman keeps an image that another one is built on.
	[ ! -s "$made" ] || tac "$made" | xargs -r podman rmi --ignore >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
	echo "vm-smoke: $*" >&2
	exit 1
}
ok() {
	echo "vm-smoke: ok, $* ($SECONDS s)"
}

go build -o "$tmp/stead" ./cmd/stead

repo=$tmp/repo
v=$("$tmp/stead" version | head -n 1)
mkdir -p "$repo/images/vm-smoke"
echo "version: ${v%-dev}" >"$repo/stead.yml"
printf 'address: %s\nfedora: 44\npublic: true\n' "$address" >"$repo/images/vm-smoke/image.yml"
for h in one-test two-test; do
	mkdir -p "$repo/hosts/$h/rootfs/usr/share/smoke"
	printf 'image: vm-smoke\nhostname: %s.example.com\ntest_host: true\n' "$h" >"$repo/hosts/$h/host.yml"
done
build() {
	local code=0
	(cd "$repo" && "$tmp/stead" build "$1") >"$tmp/log" 2>&1 || code=$?
	sed -n 's/^--> \([0-9a-f]\{12\}\)$/\1/p' "$tmp/log" >>"$made"
	[ $code -eq 0 ] || {
		tail -n 40 "$tmp/log" >&2
		fail "stead build $1 failed"
	}
}
echo v2 >"$repo/hosts/one-test/rootfs/usr/share/smoke/version"
build vm-smoke
podman tag "$address:one-test" "$v2"
echo v1 >"$repo/hosts/one-test/rootfs/usr/share/smoke/version"
build vm-smoke
ok "built the images"

# So that its pid, which names what it makes, is known.
start() {
	(cd "$repo" && exec "$tmp/stead" vm run "$@") &
	run=$!
}
finish() {
	local code=0
	wait "$run" || code=$?
	[ $code -eq "$1" ] || fail "stead vm run exited $code, not $1"
	! compgen -G "/var/tmp/stead-vm-$run-*" >/dev/null || fail "a folder of the run is left: $(compgen -G "/var/tmp/stead-vm-$run-*")"
	! podman container exists "stead-vm-$run" || fail "the container stead-vm-$run is left"
	! pgrep -f "file=/var/tmp/stead-vm-$run-" >/dev/null || fail "a QEMU of the run is left: $(pgrep -af "file=/var/tmp/stead-vm-$run-")"
	run=
}

cat >"$tmp/lib.sh" <<'EOS'
set -euo pipefail
fail() {
	echo "vm-smoke: in the command: $*" >&2
	exit 1
}
vm() { ssh -F "$STEAD_VM_SSH_CONFIG" "$@"; }
# The state of this unit is the verdict of this boot's check.
green() {
	local deadline=$((SECONDS + 300))
	until [ "$(vm "$1" systemctl is-active greenboot-healthcheck.service 2>/dev/null)" = active ]; do
		[ $SECONDS -lt $deadline ] || fail "$1 is not green: $(vm "$1" 'journalctl -b -u greenboot-healthcheck --no-pager | tail -n 20' 2>&1)"
		sleep 2
	done
}
EOS
cat >"$tmp/two.sh" <<'EOS'
. "$1/lib.sh"
for h in one-test two-test; do
	[ "$(vm "$h" cat /proc/sys/kernel/hostname)" = "$h.example.com" ] || fail "$h answers as $(vm "$h" cat /proc/sys/kernel/hostname)"
	green "$h"
done
[ "$(vm one-test cat /usr/share/smoke/version)" = v1 ] || fail "one-test does not run v1"
echo "both green"

podman push -q --tls-verify=false --digestfile "$1/digest" "$2" "$STEAD_VM_REGISTRY/stead-vm-smoke/app:one-test" >&2
boot=$(vm one-test cat /proc/sys/kernel/random/boot_id)
vm one-test systemctl start --no-block stead-update.service
deadline=$((SECONDS + 600))
until id=$(vm one-test cat /proc/sys/kernel/random/boot_id 2>/dev/null) && [ "$id" != "$boot" ]; do
	[ $SECONDS -lt $deadline ] || fail "no reboot into v2: $(vm one-test 'journalctl -b -u stead-update --no-pager | tail -n 20' 2>&1)"
	sleep 2
done
green one-test
booted=$(vm one-test bootc status --format=json | jq -r .status.booted.image.imageDigest)
[ "$booted" = "$(cat "$1/digest")" ] || fail "one-test booted $booted, not $(cat "$1/digest")"
[ "$(vm one-test cat /usr/share/smoke/version)" = v2 ] || fail "one-test does not run v2"
vm two-test true
echo "updated"
exit 7
EOS
start one-test two-test -- bash "$tmp/two.sh" "$tmp" "$v2" >"$tmp/stdout"
finish 7
[ "$(cat "$tmp/stdout")" = $'both green\nupdated' ] || fail "stdout of stead vm run: $(cat "$tmp/stdout")"
ok "two hosts at once, both green, an update by digest, exit code 7 and nothing left"

start one-test -- true
until compgen -G "/var/tmp/stead-vm-$run-*/one-test.console" >/dev/null; do
	kill -0 "$run" 2>/dev/null || fail "stead vm run ended before the VM booted"
	sleep 0.2
done
sleep 5
kill -HUP "$run"
finish 1
ok "SIGHUP while the stock system boots leaves nothing"

if [ -n "${STEAD_SMOKE_REGISTRY:-}" ] && [ -n "${STEAD_SMOKE_APP:-}" ] && [ -n "${STEAD_SMOKE_USER:-}" ] && [ -n "${STEAD_SMOKE_TOKEN:-}" ]; then
	registry=$STEAD_SMOKE_REGISTRY app=$STEAD_SMOKE_APP user=$STEAD_SMOKE_USER token=$STEAD_SMOKE_TOKEN login=real
	export REGISTRY_AUTH_FILE=$tmp/auth.json
	podman login -u "$user" --password-stdin "$registry" <<<"$token" >/dev/null
else
	registry=registry.example.com app=docker.io/library/registry:2 user=placeholder token=placeholder login=placeholder
fi

private=$registry/stead-vm-smoke/private
tags+=("$private:login-test" localhost/stead/vm-smoke-private:shared)
ssh-keygen -q -t ed25519 -N '' -C login-test -f "$tmp/host.key"
age-keygen -o "$tmp/editor.txt" 2>/dev/null
editor=$(age-keygen -y "$tmp/editor.txt")
key=$(cat "$tmp/host.key.pub")
mkdir -p "$repo/images/vm-smoke-private/apps" "$repo/hosts/login-test/secrets"
printf 'editor_keys:\n  - %s\n' "$editor" >>"$repo/stead.yml"
printf 'address: %s\nfedora: 44\n' "$private" >"$repo/images/vm-smoke-private/image.yml"
printf 'image: %s\nmemory: 64M\nport: 5000\nhost_port: 5000\n' "$app" >"$repo/images/vm-smoke-private/apps/web.yml"
printf 'image: vm-smoke-private\nhostname: login-test.example.com\ntest_host: true\nssh_host_key: %s\n' "$key" >"$repo/hosts/login-test/host.yml"
(
	umask 077
	printf 'REGISTRY_USER=%s\nREGISTRY_TOKEN=%s\n' "$user" "$token" >"$tmp/registry.env"
)
sops -e --age "$key,$editor" --input-type dotenv --output-type dotenv "$tmp/registry.env" >"$repo/hosts/login-test/secrets/registry.env.sops"
build vm-smoke-private
cat >"$tmp/login.sh" <<'EOS'
. "$1/lib.sh"
green login-test
vm login-test curl -fsS -o /dev/null http://127.0.0.1:5000/ || fail "the app does not answer"
vm login-test grep -qF "$2" /run/ostree/auth.json || fail "the host has no login for $2"
vm login-test ip -4 -o address show dev enp0s2 | grep -F ' 10.0.2.15/' >/dev/null || fail "enp0s2 does not have 10.0.2.15"
EOS
start --host-key "login-test=$tmp/host.key" login-test -- bash "$tmp/login.sh" "$tmp" "$registry"
finish 0
ok "a host behind a registry login ($login)"
echo "vm-smoke: passed in $SECONDS s"
