#!/usr/bin/env bash
# Manual: it takes about twenty minutes, plus the first download of the 600 MB cloud image.
set -euo pipefail
cd "$(dirname "$0")/.."

# The registry must be reachable from this machine and from the VM's user
# network, which reaches this machine's addresses: docker0 is one.
reg=${STEAD_VM_REGISTRY:-172.17.0.1:5077}
port=${STEAD_VM_SSH_PORT:-2233}
fc=Fedora-Cloud-Base-Generic-44-1.7.x86_64.qcow2
url=https://download.fedoraproject.org/pub/fedora/linux/releases/44/Cloud/x86_64/images
cache=${XDG_CACHE_HOME:-$HOME/.cache}/stead-vm

tmp=$(mktemp -d)
registry=stead-vm-$$
made=$tmp/made # oldest first
cleanup() {
	[ ! -s "$tmp/qemu.pid" ] || kill "$(cat "$tmp/qemu.pid")" 2>/dev/null || true
	podman rm -f -v "$registry" >/dev/null 2>&1 || true
	podman rmi --ignore "$reg/stead/app:h1" localhost/stead/app:shared "$reg/app:1" >/dev/null 2>&1 || true
	[ ! -s "$made" ] || tac "$made" | xargs -r podman rmi --ignore >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
	echo "install-vm: $*" >&2
	exit 1
}

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
export GIT_AUTHOR_NAME=vm GIT_AUTHOR_EMAIL=vm@example.com
export GIT_COMMITTER_NAME=vm GIT_COMMITTER_EMAIL=vm@example.com
export REGISTRY_AUTH_FILE=$tmp/auth.json CONTAINERS_REGISTRIES_CONF=$tmp/registries.conf

# A commit set at build time marks the CLI clean, so stead push does not refuse its image.
go build -ldflags "-X main.commit=vm" -o "$tmp/stead" ./cmd/stead

mkdir -p "$cache"
if [ ! -f "$cache/$fc" ]; then
	curl -fL -o "$cache/$fc.part" "$url/$fc"
	want=$(curl -fsSL "$url/Fedora-Cloud-44-1.7-x86_64-CHECKSUM" | sed -n "s/^SHA256 ($fc) = //p")
	[ -n "$want" ] && [ "$(sha256sum <"$cache/$fc.part" | cut -d' ' -f1)" = "$want" ] || fail "$fc does not match the release's checksum"
	mv "$cache/$fc.part" "$cache/$fc"
fi

# A registry with a login, so that the install needs the login steps.
mkdir "$tmp/htpasswd"
echo "vm:$(printf vmpass | mkpasswd -m bcrypt -s)" >"$tmp/htpasswd/htpasswd"
printf '[[registry]]\nlocation = "%s"\ninsecure = true\n' "$reg" >"$tmp/registries.conf"
podman run -d --rm --name "$registry" -p "$reg:5000" -v "$tmp/htpasswd:/auth:Z" -e REGISTRY_AUTH=htpasswd \
	-e REGISTRY_AUTH_HTPASSWD_REALM=vm -e REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd docker.io/library/registry:2 >/dev/null
for _ in $(seq 20); do
	! podman login -u vm -p vmpass "$reg" >/dev/null 2>&1 || break
	sleep 0.5
done
podman push -q --digestfile "$tmp/app.digest" docker.io/library/registry:2 "$reg/app:1" || fail "cannot push the app image to $reg"

ssh-keygen -q -t ed25519 -N '' -C stead-vm -f "$tmp/login"
age-keygen -o "$tmp/editor.txt" 2>/dev/null
editor=$(age-keygen -y "$tmp/editor.txt")
vm=(ssh -i "$tmp/login" -p "$port" -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=no
	-o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5)

# A stock seed: the key goes to the default user fedora, and cloud-init gives
# root the same key behind a command= that refuses the login. The drop-in is
# there only because the test registry is plain http.
mkdir "$tmp/seed"
printf 'instance-id: stead-vm\nlocal-hostname: h1\n' >"$tmp/seed/meta-data"
{
	echo '#cloud-config'
	echo 'ssh_authorized_keys:'
	echo "  - $(cat "$tmp/login.pub")"
	echo 'write_files:'
	echo '  - path: /etc/containers/registries.conf.d/99-vm.conf'
	echo '    content: |'
	sed 's/^/      /' "$tmp/registries.conf"
} >"$tmp/seed/user-data"
mkfs.vfat -C -n CIDATA "$tmp/seed.img" 2048 >/dev/null
mcopy -i "$tmp/seed.img" "$tmp/seed/user-data" "$tmp/seed/meta-data" ::
fw=$(find /usr/share/edk2 /usr/share/OVMF -name 'OVMF_CODE*.fd' 2>/dev/null | grep -vi secboot | head -1)
vars=$(find /usr/share/edk2 /usr/share/OVMF -name 'OVMF_VARS*.fd' 2>/dev/null | grep -vi secboot | head -1)
[ -n "$fw" ] && [ -n "$vars" ] || fail "no OVMF firmware under /usr/share/edk2 or /usr/share/OVMF"
cp "$vars" "$tmp/vars.fd"
qemu-img create -q -f qcow2 -b "$cache/$fc" -F qcow2 "$tmp/disk.qcow2" 20G
qemu-system-x86_64 -name stead-vm -machine q35,accel=kvm -cpu host -smp 2 -m 4096 \
	-drive if=pflash,format=raw,readonly=on,file="$fw" -drive if=pflash,format=raw,file="$tmp/vars.fd" \
	-drive file="$tmp/disk.qcow2",if=virtio,format=qcow2 -drive file="$tmp/seed.img",if=virtio,format=raw \
	-netdev user,id=n0,hostfwd=tcp:127.0.0.1:"$port"-:22 -device virtio-net-pci,netdev=n0 \
	-display none -serial file:"$tmp/console.log" -daemonize -pidfile "$tmp/qemu.pid"
start=$SECONDS

up() {
	for _ in $(seq 150); do
		! "${vm[@]}" "$1@127.0.0.1" true 2>/dev/null || return 0
		sleep 2
	done
	tail -n 20 "$tmp/console.log" >&2
	fail "no ssh login as $1"
}
up fedora
"${vm[@]}" fedora@127.0.0.1 'cloud-init status --wait >/dev/null; set -e
	command -v podman >/dev/null || sudo dnf -y -q install podman
	command -v nft >/dev/null || sudo dnf -y -q install nftables'
# Docker sets this policy, which cuts off podman's own network. bootc pulls the
# app image inside the container, so step 2 fails here without --network=host.
"${vm[@]}" fedora@127.0.0.1 'sudo nft "add table ip filter; add chain ip filter FORWARD { type filter hook forward priority 0; policy drop; }"'

# OpenSSH 10.2 prints a "# <host> SSH-2.0-..." line on stdout before the key.
key=$(ssh-keyscan -p "$port" -t ed25519 127.0.0.1 2>/dev/null | grep -v '^#' | cut -d' ' -f2-)
[ -n "$key" ] || fail "ssh-keyscan read no ed25519 key"

repo=$tmp/repo
mkdir -p "$repo"/images/app/{apps,rootfs/etc/containers/registries.conf.d,rootfs/usr/share/vm} "$repo"/hosts/h1/secrets
v=$("$tmp/stead" version | head -n 1)
printf 'version: %s\neditor_keys:\n  - %s\n' "${v%-dev}" "$editor" >"$repo/stead.yml"
printf 'address: %s/stead/app\nfedora: 44\nplugins:\n  caddy: {version: 2.10.2}\n' "$reg" >"$repo/images/app/image.yml"
# The app is a registry, which answers 200 on / at port 5000. The site address
# has no host name, so a request by IP matches it and Caddy asks for no certificate.
printf 'image: %s/app:1\nmemory: 64M\nport: 5000\nhost_port: 5000\ncaddy: {domain: ":8080"}\n' "$reg" >"$repo/images/app/apps/web.yml"
echo v1 >"$repo/images/app/rootfs/usr/share/vm/version"
cp "$tmp/registries.conf" "$repo/images/app/rootfs/etc/containers/registries.conf.d/99-vm.conf"
printf 'image: app\nhostname: h1.example.com\nssh_host_key: %s\n' "$key" >"$repo/hosts/h1/host.yml"
printf 'REGISTRY_USER=vm\nREGISTRY_TOKEN=vmpass\n' >"$tmp/registry.env"
sops -e --age "$key,$editor" --input-type dotenv --output-type dotenv "$tmp/registry.env" >"$repo/hosts/h1/secrets/registry.env.sops"
git -C "$repo" init -q -b main
git -C "$repo" add -A
git -C "$repo" commit -q -m vm
git clone -q --bare "$repo" "$tmp/origin.git"
git -C "$repo" remote add origin "$tmp/origin.git"

code=0
(cd "$repo" && "$tmp/stead" install h1) >"$tmp/steps" 2>"$tmp/log" || code=$?
sed -n 's/^--> \([0-9a-f]\{12\}\)$/\1/p' "$tmp/log" >>"$made"
if [ $code -ne 0 ]; then
	tail -n 40 "$tmp/log" >&2
	fail "stead install h1 failed"
fi
cat "$tmp/steps"

step() {
	awk -v n="$1." '/^[0-9]+\. /{on = ($1 == n)} on && /^    /{print substr($0, 5)}' "$tmp/steps"
}

# Root holds only cloud-init's command= line, so step 2 must stop and print the fix.
if out=$(step 2 | "${vm[@]}" fedora@127.0.0.1 sudo bash -s 2>&1); then
	fail "step 2 installed with only a command= key for root: $out"
fi
fix=$(sed -n 's/^stopped: .*: //p' <<<"$out")
[ -n "$fix" ] || fail "step 2 did not stop with a fix: $out"
echo "install-vm: ok, step 2 stops: $fix"
# shellcheck disable=SC2001 # the first ~<user> on each line, as the owner would edit it
sed 's/~<user>/~fedora/' <<<"$fix" | "${vm[@]}" fedora@127.0.0.1 sudo bash -s

# podman login reads the password only from a terminal. It reads the username
# through a buffer that takes, and loses, the lines already typed after it. So
# each line goes in only after the prompt it answers shows in the output. Bash
# can print two root prompts at once, so a count of prompts does not tell when
# a step has run: each step goes in only after the one before printed a marker.
mkfifo "$tmp/root.in"
timeout 1800 "${vm[@]}" -tt fedora@127.0.0.1 sudo -i >"$tmp/install.log" 2>&1 <"$tmp/root.in" &
session=$!
exec 3>"$tmp/root.in"
seen() {
	until [ "$(grep -aoF -- "$1" "$tmp/install.log" | wc -l)" -ge "$2" ]; do
		kill -0 "$session" 2>/dev/null || {
			tail -n 40 "$tmp/install.log" >&2
			fail "the install session ended before \"$1\" number $2"
		}
		sleep 1
	done
}
# The typed line, which the terminal echoes, does not hold the marker that printf prints.
ran() {
	printf '%s\n' "printf '%s-%s\n' stead-step-$1 done" >&3
	seen "stead-step-$1-done" 1
}
seen ']# ' 1; step 1 >&3
seen 'Username:' 1; echo vm >&3
seen 'Password:' 1; echo vmpass >&3
ran 1
step 2 >&3; ran 2
step 3 >&3; ran 3
step 4 >&3
wait "$session" || true
exec 3>&-
grep -q 'Installation complete' "$tmp/install.log" || {
	tail -n 40 "$tmp/install.log" >&2
	fail "the install did not complete"
}

sleep 10 # until the old system stops answering
up root
h1() {
	"${vm[@]}" root@127.0.0.1 "$@"
}
# greenboot-healthcheck.service is a oneshot that stays active after it exits,
# so it is active only after this boot's check passed. That is a verdict on the
# apps only while an update is being tried: any other boot, such as the first,
# passes with a broken app too. boot_success in grubenv is no verdict at all:
# GRUB cannot clear it on a btrfs /boot, so the last green boot's 1 stays. This
# poll and the ones below take a failed ssh as "not yet", because sshd refuses
# logins during a reboot.
green() {
	local deadline=$((SECONDS + 300))
	until [ "$(h1 systemctl is-active greenboot-healthcheck.service 2>/dev/null)" = active ]; do
		[ $SECONDS -lt $deadline ] || fail "$1: $(h1 'journalctl -b -u greenboot-healthcheck --no-pager | tail -n 20' 2>&1)"
		sleep 5
	done
}
green "the first boot is not green"
[ "$(h1 'journalctl --list-boots -q | wc -l')" = 1 ] || fail "the host booted more than once"
echo "install-vm: green $((SECONDS - start)) s after the VM booted"

[ "$(ssh-keyscan -p "$port" -t ed25519 127.0.0.1 2>/dev/null | grep -v '^#' | cut -d' ' -f2-)" = "$key" ] || fail "the host's ed25519 key is not ssh_host_key"
h1 "grep -qF '$reg' /run/ostree/auth.json" || fail "stead-secrets wrote no registry login to /run/ostree/auth.json"
# bootc 1.17.1 lists the images in its own storage, the bound ones too, as type "unified".
images=$(h1 'bootc image list --type host --format json' || true)
grep -qF "\"image\": \"$reg/app@$(<"$tmp/app.digest")\"" <<<"$images" || fail "the bound image $reg/app@$(<"$tmp/app.digest") is not in bootc's storage: $images"
mounts=$(h1 'grep " /boot " /proc/self/mountinfo' || true)
! grep -q autofs <<<"$mounts" || fail "/boot is an automount: $mounts"

[ "$(h1 systemctl is-active caddy.service)" = active ] || fail "caddy.service is not active"
h1 "grep -q '^units=.*caddy\.service' /usr/lib/greenboot/check/required.d/50-stead-apps.sh" || fail "the boot check does not require caddy.service"
# Caddy answers a request that
# matches no site itself, with an empty 200.
reply=$(h1 curl -fsS -D - -o /dev/null http://127.0.0.1:8080/) || fail "nothing answers on port 8080"
grep -qi '^via: .*caddy' <<<"$reply" || fail "the answer on port 8080 did not come through Caddy: $reply"
echo "install-vm: ok, Caddy proxies port 8080 to the app"

# release <name> commits the repo and pushes the commit to origin, because
# stead push takes only an image built from origin's tip.
release() {
	local out code=0
	(cd "$repo" && git add -A && git commit -q -m "$1" && git push -q origin main &&
		"$tmp/stead" build >/dev/null && "$tmp/stead" push app h1) >"$tmp/pushed" 2>"$tmp/log" || code=$?
	sed -n 's/^--> \([0-9a-f]\{12\}\)$/\1/p' "$tmp/log" >>"$made"
	if [ $code -ne 0 ]; then
		tail -n 40 "$tmp/log" >&2
		fail "the build or the push of $1 failed"
	fi
	out=$(sed -n 's/^h1 //p' "$tmp/pushed")
	[ -n "$out" ] || fail "stead push printed no digest for h1: $(cat "$tmp/pushed")"
	echo "$out"
}
# The updater reboots the host, so a start that waits would end with the ssh
# session and stop this script.
update() {
	local id boot deadline=$((SECONDS + 600))
	boot=$(h1 cat /proc/sys/kernel/random/boot_id) || fail "cannot read the host's boot ID before the update to $1"
	h1 systemctl start --no-block stead-update.service || fail "cannot start stead-update.service for the update to $1"
	until id=$(h1 cat /proc/sys/kernel/random/boot_id 2>/dev/null) && [ -n "$id" ] && [ "$id" != "$boot" ]; do
		[ $SECONDS -lt $deadline ] || fail "the updater did not reboot the host into $1: $(h1 'journalctl -b -u stead-update --no-pager | tail -n 20' 2>&1)"
		sleep 2
	done
}
digest() {
	h1 bash -s "$1" <<-'EOF'
		bootc status --format=json | python3 -c '
		import json, sys
		d = json.load(sys.stdin)["status"][sys.argv[1]]
		print(d["image"]["imageDigest"] if d and d.get("image") else "")' "$1"
	EOF
}

echo v2 >"$repo/images/app/rootfs/usr/share/vm/version"
v2=$(release v2)
update v2
green "the boot of v2 is not green"
booted=$(digest booted)
[ "$booted" = "$v2" ] || fail "the host booted $booted after the update, not $v2"
[ "$(h1 cat /usr/share/vm/version)" = v2 ] || fail "/usr/share/vm/version does not read v2 after the update"
echo "install-vm: ok, updated to $v2"

# greenboot 0.16.6 boots a red image four times, then rolls back, so the limit
# is 12 minutes. The host already holds app:1, so v3 brings no new app image.
printf 'image: %s/app:1\nmemory: 64M\nquadlet:\n  Container: ["Exec=/bin/false"]\n' "$reg" >"$repo/images/app/apps/bad.yml"
v3=$(release v3)
update v3
# A counter that counts down never reads 3: the first red boot sets it to 3 and
# the next one reads 2. On a host whose /boot is on btrfs it stayed at 3, and
# greenboot rebooted the red image until the limit.
stuck() {
	fail "greenboot never counted the boot counter down: $(h1 'journalctl --no-pager | grep -i greenboot | tail -n 40' 2>&1)"
}
deadline=$((SECONDS + 720))
until booted=$(digest booted 2>/dev/null) && [ "$booted" = "$v2" ] && h1 grep -qxF -- "$v3" /var/lib/stead/bad-digests 2>/dev/null; do
	[ $SECONDS -lt $deadline ] || fail "the host did not roll back from $v3 to $v2 and list $v3 in bad-digests: $(h1 'cat /var/lib/stead/bad-digests; journalctl --no-pager | grep -i greenboot | tail -n 40' 2>&1)"
	n=$(h1 "journalctl --no-pager | grep -cF 'Boot counter is 3, rebooting'" 2>/dev/null) || n=0
	[ "${n:-0}" -lt 2 ] || stuck
	sleep 5
done
rollback=$(digest rollback)
[ "$rollback" = "$v3" ] || fail "bootc's rollback image is $rollback, not $v3"
h1 "journalctl --no-pager | grep -qF 'Boot counter exhausted and next-deployment-id is set - initiating rollback'" || fail "the journal does not show that greenboot started the rollback"
h1 "journalctl --no-pager | grep -qF 'Boot counter is 2, rebooting to try again'" || stuck
echo "install-vm: ok, greenboot rolled $v3 back to $v2"

# The registry still holds v3 for h1, so the updater downloads it again and
# must refuse it. Nothing reboots, so this start waits.
h1 systemctl start stead-update.service || fail "stead-update.service did not run to its end"
[ "$(h1 systemctl show -p Result --value stead-update.service)" = success ] || fail "stead-update.service did not end with success"
h1 "journalctl -b -u stead-update.service --no-pager | grep -qF 'stead-update: $v3 failed its health checks on this host before, not applying it'" ||
	fail "the updater did not refuse $v3: $(h1 'journalctl -b -u stead-update --no-pager | tail -n 20' 2>&1)"
staged=$(digest staged)
[ -z "$staged" ] || fail "the updater left $staged staged"
echo "install-vm: ok, the updater skips $v3"
echo "install-vm: passed $((SECONDS - start)) s after the VM booted"
