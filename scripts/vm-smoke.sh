#!/usr/bin/env bash
# Manual: it runs stead vm run with real VMs. It needs /dev/kvm, about 8 GB of
# free memory and about 30 minutes, plus the first download of the cloud disk.
#
# The host behind a registry login has a placeholder login and a public app image.
# With these four set it has a real login and an app image that needs it:
#   STEAD_SMOKE_REGISTRY  a registry with TLS that both this machine and a VM reach
#   STEAD_SMOKE_APP       an app image in it that answers on port 5000, such as a copy of registry:2
#   STEAD_SMOKE_USER, STEAD_SMOKE_TOKEN  a login that can pull it
set -euo pipefail
cd "$(dirname "$0")/.."

# Not $TMPDIR, because red-test's second disk takes over 2 GB and /tmp is often RAM.
tmp=$(mktemp -d -p /var/tmp)
address=registry.example.com/stead-vm-smoke/app
v2=localhost/stead-vm-smoke-$$:v2
tags=("$v2" "$address:one-test" "$address:two-test" "$address:red-test" localhost/stead/vm-smoke:shared)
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
for h in one-test two-test red-test; do
	mkdir -p "$repo/hosts/$h/rootfs/usr/share/smoke"
	printf 'image: vm-smoke\nhostname: %s.example.com\ntest_host: true\n' "$h" >"$repo/hosts/$h/host.yml"
done
install -D -m 755 /dev/stdin "$repo/hosts/red-test/rootfs/usr/lib/greenboot/check/required.d/90-smoke.sh" <<'EOS'
#!/bin/sh
[ -e /var/smoke-red ] || exit 0
echo red >>/var/smoke-red
exit 1
EOS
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
vm() { ssh -F "$STEAD_VM_SSH_CONFIG" -o ConnectTimeout=5 -o ServerAliveInterval=5 "$@"; }
boot_id() { vm "$1" cat /proc/sys/kernel/random/boot_id; }
rebooted() {
	local deadline=$((SECONDS + $3)) id
	until id=$(boot_id "$1" 2>/dev/null) && [ "$id" != "$2" ]; do
		[ $SECONDS -lt $deadline ] || return 1
		sleep 2
	done
}
# The state of this unit is the verdict of this boot's check.
green() {
	local deadline=$((SECONDS + 300))
	until [ "$(vm "$1" systemctl is-active greenboot-healthcheck.service 2>/dev/null)" = active ]; do
		[ $SECONDS -lt $deadline ] || fail "$1 is not green: $(vm "$1" 'journalctl -b -u greenboot-healthcheck --no-pager | tail -n 20' 2>&1)"
		sleep 2
	done
}
update() {
	local boot booted
	podman push -q --tls-verify=false --digestfile "$3/digest" "$2" "$STEAD_VM_REGISTRY/stead-vm-smoke/app:$1" >&2
	boot=$(boot_id "$1")
	vm "$1" systemctl start --no-block stead-update.service
	rebooted "$1" "$boot" 600 || fail "$1 does not reboot into $2: $(vm "$1" 'journalctl -b -u stead-update --no-pager | tail -n 20' 2>&1)"
	green "$1"
	booted=$(vm "$1" bootc status --format=json | jq -r .status.booted.image.imageDigest)
	[ "$booted" = "$(cat "$3/digest")" ] || fail "$1 booted $booted, not $(cat "$3/digest")"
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

update one-test "$2" "$1"
[ "$(vm one-test cat /usr/share/smoke/version)" = v2 ] || fail "one-test does not run v2"
vm two-test true
echo "updated"
exit 7
EOS
start one-test two-test -- bash "$tmp/two.sh" "$tmp" "$v2" >"$tmp/stdout"
finish 7
[ "$(cat "$tmp/stdout")" = $'both green\nupdated' ] || fail "stdout of stead vm run: $(cat "$tmp/stdout")"
ok "two hosts at once, both green, an update by digest, exit code 7 and nothing left"

cat >"$tmp/red.sh" <<'EOS'
. "$1/lib.sh"
h=red-test
gives_up() {
	local boot now='' last='' same=0 tries deadline=$((SECONDS + 600))
	boot=$(boot_id $h)
	vm $h ': >/var/smoke-red && systemctl reboot' || true # the reboot drops the connection
	rebooted $h "$boot" 180 || fail "$1: $h does not answer after a reboot"
	# A next try would come within half a minute.
	while [ $same -lt 30 ]; do
		[ $SECONDS -lt $deadline ] || fail "$1: $h does not come to rest: $now"
		now=$(vm $h 'cat /proc/sys/kernel/random/boot_id; wc -l </var/smoke-red; systemctl is-active greenboot-healthcheck.service' 2>/dev/null) || true
		tries=$(sed -n 2p <<<"$now")
		[ "${tries:-0}" -le 4 ] || fail "$1: $h keeps rebooting, this is boot $tries"
		if [[ $now == *failed ]] && [ "$now" = "$last" ]; then same=$((same + 1)); else same=0; fi
		last=$now
		sleep 2
	done
	[ "$tries" = 4 ] || fail "$1: $h gave up after $tries boots"
	now=$(vm $h grub2-editenv /boot/grub2/grubenv list)
	[[ $now != *boot_counter=* ]] || fail "$1: $h gave up and kept the counter: $now"
	vm $h '! touch /boot/smoke 2>/dev/null' || fail "$1: /boot is writable"
	now=$(vm $h cat /var/lib/stead/bad-digests) || fail "$1: cannot read bad-digests"
	[ -z "$now" ] || fail "$1: a red boot without an update is on the bad list: $now"
	echo "$1: at rest after $tries boots ($SECONDS s)" >&2
}

green $h
boot=$(vm $h findmnt -rno FSTYPE,OPTIONS /boot)
[[ $boot == 'btrfs ro,'* ]] || fail "/boot is $boot, not a read-only btrfs"
gives_up btrfs
echo "btrfs"

vm $h bash -s registry.example.com/stead-vm-smoke/app:$h <<'EOH' >&2
set -euo pipefail
podman pull -q "$1"
podman run --rm --privileged --pid=host --security-opt label=type:unconfined_t \
	-v /dev:/dev -v /var/lib/containers:/var/lib/containers -v /root/.ssh:/keys:ro "$1" \
	bootc install to-disk --wipe --filesystem ext4 --root-ssh-authorized-keys /keys/authorized_keys --target-imgref "$1" /dev/vdc
mount --mkdir /dev/vdc3 /run/new
etc=$(echo /run/new/ostree/deploy/default/deploy/*.0/etc)
install -m 600 /etc/ssh/ssh_host_ed25519_key* "$etc/ssh/"
install -m 644 /etc/containers/registries.conf.d/99-stead-vm.conf "$etc/containers/registries.conf.d/"
umount /run/new
efibootmgr -q -c -d /dev/vdc -p 2 -L ext4 -l '\EFI\fedora\shimx64.efi'
EOH
boot=$(boot_id $h)
vm $h systemctl reboot || true
rebooted $h "$boot" 180 || fail "the system on the ext4 disk does not come up"
green $h
[ "$(vm $h stat -f -c %T /boot)" = ext2/ext3 ] || fail "/boot is not on the ext4 disk"
state=$(vm $h systemctl show -P LoadState boot.automount)
[ "$state" = masked ] || fail "boot.automount is $state on the ext4 disk, not masked"
mounts=$(vm $h 'grep " /boot " /proc/self/mountinfo')
[[ $mounts != *autofs* ]] || fail "/boot is an automount on the ext4 disk: $mounts"
gives_up ext4
# Only before the update, because after it the second boot entry is the old
# image, and a host that keeps the counter comes back too.
gives_up "ext4 after a plain reboot"
update $h "$2" "$1"
echo "ext4"
EOS
qemu-img create -q -f qcow2 "$tmp/ext4.qcow2" 30G
start --qemu-args "red-test=-drive if=virtio,format=qcow2,file=$tmp/ext4.qcow2" red-test -- bash "$tmp/red.sh" "$tmp" "$v2" >"$tmp/stdout"
finish 0
[ "$(cat "$tmp/stdout")" = $'btrfs\next4' ] || fail "stdout of stead vm run: $(cat "$tmp/stdout")"
ok "a check that always fails: four boots on btrfs and on ext4, a plain reboot and an update after it"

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
install -D -m 755 /dev/stdin "$repo/hosts/login-test/rootfs/usr/lib/stead/alert.d/50-smoke" <<'EOS'
#!/bin/sh
{ echo "$1: $2"; sed 's/^/  /'; } >>/var/smoke-alerts
EOS
build vm-smoke-private
cat >"$tmp/login.sh" <<'EOS'
. "$1/lib.sh"
green login-test
vm login-test curl -fsS -o /dev/null http://127.0.0.1:5000/ || fail "the app does not answer"
vm login-test grep -qF "$2" /run/ostree/auth.json || fail "the host has no login for $2"
vm login-test ip -4 -o address show dev enp0s2 | grep -F ' 10.0.2.15/' >/dev/null || fail "enp0s2 does not have 10.0.2.15"

listed=$(vm login-test cat /var/lib/stead/bad-digests)
boot=$(boot_id login-test)
vm login-test 'mkdir -p /etc/systemd/system/web.service.d && printf "[Service]\nExecStart=\nExecStart=/bin/false\n" >/etc/systemd/system/web.service.d/50-smoke.conf'
vm login-test rm -f /var/smoke-alerts
vm login-test systemctl reboot || true # the reboot drops the connection
rebooted login-test "$boot" 180 || fail "login-test does not answer after a reboot"
boot=$(boot_id login-test)
green login-test
[ "$(boot_id login-test)" = "$boot" ] || fail "a broken app without an update rebooted login-test"
! vm login-test systemctl is-active web.service >/dev/null || fail "web.service is active, so the boot check had no broken app"
alerts=$(vm login-test cat /var/smoke-alerts) || fail "the broken app sent no alert"
[ "$(grep -v '^  ' <<<"$alerts")" = "warning: login-test.example.com: apps failed their boot check, and there is no update to undo" ] || fail "the alerts are not one warning: $alerts"
grep -qxF '  web.service is not active' <<<"$alerts" || fail "the alert does not name web.service: $alerts"
now=$(vm login-test cat /var/lib/stead/bad-digests)
[ "$now" = "$listed" ] || fail "bad-digests held '$listed' and now holds '$now'"
echo "broken app without an update: still boot $boot, alerts: $alerts" >&2
EOS
start --host-key "login-test=$tmp/host.key" login-test -- bash "$tmp/login.sh" "$tmp" "$registry"
finish 0
ok "a host behind a registry login ($login)"
ok "a broken app without an update: no reboot, one alert and nothing on the bad list"
echo "vm-smoke: passed in $SECONDS s"
