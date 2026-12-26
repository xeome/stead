#!/usr/bin/env bash
# It needs podman, skopeo, git, go and a network,
# and takes about two minutes.
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
registry=stead-smoke-$$
tags=()
made=$tmp/made # every image a build made, oldest first
cleanup() {
	podman rm -f "$registry" >/dev/null 2>&1 || true
	[ ${#tags[@]} -eq 0 ] || podman rmi --ignore "${tags[@]}" >/dev/null 2>&1 || true
	# Newest first, because podman keeps an image that another one is built on.
	[ ! -s "$made" ] || tac "$made" | xargs -r podman rmi --ignore >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
	echo "build-smoke: $*" >&2
	exit 1
}

# The repo's git must not read the user's settings, and needs a name to commit.
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
export GIT_AUTHOR_NAME=smoke GIT_AUTHOR_EMAIL=smoke@example.com
export GIT_COMMITTER_NAME=smoke GIT_COMMITTER_EMAIL=smoke@example.com

# A commit set at build time marks the CLI clean, so uncommitted work here does not make stead push refuse.
go build -ldflags "-X main.commit=smoke" -o "$tmp/stead" ./cmd/stead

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

repo=$tmp/repo
units=usr/lib/systemd/system
mkdir -p "$repo"/layers/base/rootfs/{etc,$units} "$repo"/images/app/{apps,rootfs/etc/systemd/system/web.service.d,rootfs/$units} \
	"$repo"/hosts/one/rootfs/{usr/share/private,etc/systemd/system,etc/stead/caddy} "$repo"/hosts/two
v=$("$tmp/stead" version | head -n 1)
echo "version: ${v%-dev}" >"$repo/stead.yml"
echo "local.conf" >"$repo/.gitignore"
caddy_module=github.com/mholt/caddy-ratelimit
printf 'address: %s/stead/app\nfedora: 44\npublic: true\nimports:\n  - base\nplugins:\n  caddy: {version: 2.10.2, modules: [%s@v0.1.0]}\n' "$addr" "$caddy_module" >"$repo/images/app/image.yml"
printf 'image: %s\nmemory: 64M\nport: 5000\nhost_port: 8000\ncaddy: {domain: app.example.com}\n' "$app" >"$repo/images/app/apps/web.yml"
printf 'one-snippet.example.com {\n\trespond "one"\n}\n' >"$repo/hosts/one/rootfs/etc/stead/caddy/one.caddy"
echo "Smoke." >"$repo/images/app/rootfs/etc/issue"
echo "ignored" >"$repo/images/app/rootfs/etc/local.conf"
echo "RUN mkdir -m 0700 /usr/share/private" >"$repo/layers/base/Containerfile"
echo "Smoke." >"$repo/layers/base/rootfs/etc/motd"
ln -s /dev/null "$repo/layers/base/rootfs/$units/smoke-masked.service"
mkdir "$repo/layers/base/rootfs/$units/boot.automount.d"
printf '[Automount]\nTimeoutIdleSec=0\n' >"$repo/layers/base/rootfs/$units/boot.automount.d/50-smoke.conf"
ln -s /var/lib/smoke "$repo/layers/base/rootfs/etc/smoke-link"
printf '[Service]\nExecStart=/usr/bin/true\n\n[Install]\nWantedBy=multi-user.target\n' >"$repo/layers/base/rootfs/$units/smoke-replaced.service"
ln -s /dev/null "$repo/images/app/rootfs/$units/smoke-replaced.service"
printf '[Service]\nExecStart=/usr/bin/true\n\n[Install]\nWantedBy=multi-user.target\n' >"$repo/layers/base/rootfs/$units/smoke-etc-masked.service"
ln -s /dev/null "$repo/images/app/rootfs/etc/systemd/system/smoke-etc-masked.service"
printf '[Service]\nLimitNOFILE=4096\n' >"$repo/images/app/rootfs/etc/systemd/system/web.service.d/limits.conf"
# Any output of quadlet fails the build, so quadlet must print nothing for a valid drop-in.
mkdir -p "$repo/images/app/rootfs/usr/share/containers/systemd/web.container.d"
printf '[Container]\nLabel=smoke=1\n' >"$repo/images/app/rootfs/usr/share/containers/systemd/web.container.d/50-smoke.conf"
printf 'image: app\nhostname: one.example.com\n' >"$repo/hosts/one/host.yml"
printf 'image: app\nhostname: two.example.com\n' >"$repo/hosts/two/host.yml"
echo "note" >"$repo/hosts/one/rootfs/usr/share/private/note"
printf '[Service]\nExecStart=/usr/bin/true\n\n[Install]\nWantedBy=multi-user.target\n' >"$repo/hosts/one/rootfs/etc/systemd/system/hello.service"
git -C "$repo" init -q
git -C "$repo" add -A
git -C "$repo" commit -q -m smoke
commit=$(git -C "$repo" rev-parse HEAD)

shared=localhost/stead/app:shared
one=$addr/stead/app:one
two=$addr/stead/app:two
tags=("$shared" "$one" "$two")

build() {
	local code=0
	(cd "$repo" && "$tmp/stead" build) >"$tmp/report" 2>"$tmp/log" || code=$?
	sed -n 's/^--> \([0-9a-f]\{12\}\)$/\1/p' "$tmp/log" >>"$made"
	return $code
}
fails() {
	if build; then
		fail "$1: the build passed"
	fi
	# stead prints check failures on stdout and the build's output on stderr.
	if ! grep -qF -- "$2" "$tmp/log" "$tmp/report"; then
		tail -n 40 "$tmp/log" "$tmp/report" >&2
		fail "$1: the output does not hold: $2"
	fi
	git -C "$repo" checkout -q -- .
	git -C "$repo" clean -qfd
	echo "build-smoke: ok, the build fails: $1"
}
in_image() {
	podman run --rm --network=none "$1" sh -euc "$2"
}
enabled() {
	podman run --rm --network=none "$1" systemctl is-enabled "$2" 2>/dev/null || true
}
label() {
	podman image inspect --format "{{index .Labels \"$2\"}}" "$1"
}
layers() {
	podman image inspect --format '{{range .RootFS.Layers}}{{.}} {{end}}' "$1"
}

start=$SECONDS
if ! build; then
	tail -n 60 "$tmp/log" >&2
	fail "the build of a good repo failed"
fi
echo "build-smoke: the first build took $((SECONDS - start)) s"

grep -qxF "app: stead-update.timer off: no update time in image.yml" "$tmp/report" || fail "the report does not hold the update timer off: $(cat "$tmp/report")"
grep -qxF "one: hello.service on: rootfs/ unit with [Install]" "$tmp/report" || fail "the report does not hold hello.service on: $(cat "$tmp/report")"

in_image "$shared" 'rpm -q greenboot >/dev/null && ! rpm -q greenboot-default-health-checks >/dev/null' || fail "greenboot is missing, or its default health checks are there"
in_image "$shared" 'sops --version | grep -q 3.13.3' || fail "sops 3.13.3 does not run"
for unit in stead-secrets.service greenboot-healthcheck.service; do
	[ "$(enabled "$shared" $unit)" = enabled ] || fail "$unit is not enabled"
done
[ "$(enabled "$shared" bootc-fetch-apply-updates.timer)" = disabled ] || fail "bootc-fetch-apply-updates.timer is not disabled"
[ "$(enabled "$shared" boot.automount)" = masked ] || fail "boot.automount is not masked"
[ "$(enabled "$one" hello.service)" = enabled ] || fail "host one's hello.service is not enabled"
for unit in smoke-replaced.service smoke-etc-masked.service; do
	[ "$(enabled "$shared" $unit)" = masked ] || fail "$unit is not masked"
	grep -qxF "app: $unit off: masked in image app rootfs/" "$tmp/report" || fail "the report does not hold $unit off: $(cat "$tmp/report")"
	[ "$(grep -c "$unit" "$tmp/report")" = 1 ] || fail "the report holds $unit more than once: $(cat "$tmp/report")"
done
in_image "$shared" 'grep -q "^/var/lib/stead(/.\*)? .*container_file_t" /etc/selinux/targeted/contexts/files/file_contexts.local' || fail "the data root has no SELinux label"
in_image "$shared" "grep -q '^Image=$addr/app@sha256:' /usr/share/containers/systemd/web.container" || fail "the app image is not pinned to a digest"

grep -qxF "app: caddy on: an app sets caddy" "$tmp/report" || fail "the report does not hold caddy on: $(cat "$tmp/report")"
grep -qxF "app: caddy.service on: plugin caddy checks it at boot" "$tmp/report" || fail "the report does not hold caddy.service on: $(cat "$tmp/report")"
[ "$(enabled "$shared" caddy.service)" = enabled ] || fail "caddy.service is not enabled"
in_image "$shared" "caddy build-info | grep -qF $caddy_module" || fail "/usr/bin/caddy is not built with $caddy_module"
in_image "$shared" 'getent passwd caddy >/dev/null' || fail "the image has no caddy user"
# shellcheck disable=SC2016 # expands in the image
in_image "$shared" 'out=$(systemd-analyze verify caddy.service 2>&1) && [ -z "$out" ] || { printf "%s\n" "$out" >&2; exit 1; }' || fail "systemd-analyze verify caddy.service failed"
in_image "$shared" 'semanage boolean -l -C | grep -q "^httpd_can_network_connect *(on"' || fail "httpd_can_network_connect is not on"
in_image "$one" 'caddy adapt --config /usr/share/stead/caddy/Caddyfile 2>/dev/null | grep -q one-snippet.example.com' || fail "host one's Caddy snippet is not imported"
! grep -q '^Lint warning' "$tmp/log" || fail "bootc container lint warns: $(grep -A3 '^Lint warning' "$tmp/log")"

# The fragment made the folder 0700. The host's file in it must not reset that.
got=$(in_image "$one" 'stat -c "%a %u:%g" /usr/share/private; stat -c "%u:%g" /usr/share/private/note /etc/motd /etc/issue /usr/libexec/stead/update /etc/hostname')
[ "$got" = "700 0:0"$'\n0:0\n0:0\n0:0\n0:0\n0:0' ] || fail "modes and owners in host one: $got"
in_image "$one" 'test ! -e /etc/local.conf' || fail "the image holds /etc/local.conf, which git ignores"
# shellcheck disable=SC2016 # expands in the image
in_image "$one" 'test "$(readlink /etc/smoke-link)" = /var/lib/smoke && test "$(readlink /usr/lib/systemd/system/smoke-masked.service)" = /dev/null' ||
	fail "the layer's symlinks are not in the image"

for image in "$shared" "$one" "$two"; do
	[ "$(label "$image" org.opencontainers.image.revision)" = "$commit" ] || fail "$image: the revision label is not $commit"
	[ -n "$(label "$image" stead.cli.revision)" ] || fail "$image: no stead.cli.revision label"
	case $(label "$image" stead.cli.modified) in
	true | false) ;;
	*) fail "$image: stead.cli.modified is neither true nor false" ;;
	esac
done
case $(layers "$one") in
"$(layers "$shared")"?*) ;;
*) fail "host one is not built on the shared image" ;;
esac
echo "build-smoke: ok, the images of a good repo"

git clone -q --bare "$repo" "$tmp/origin.git"
git -C "$repo" remote add origin "$tmp/origin.git"
if ! (cd "$repo" && "$tmp/stead" push) >"$tmp/pushed" 2>"$tmp/log"; then
	tail -n 20 "$tmp/log" >&2
	fail "stead push failed"
fi
[ "$(cut -d' ' -f1 "$tmp/pushed" | tr '\n' ' ')" = "one two " ] || fail "stead push printed: $(cat "$tmp/pushed")"
while read -r host digest; do
	[ "$digest" = "$(skopeo inspect --format '{{.Digest}}' "docker://$addr/stead/app:$host")" ] || fail "host $host: stead push printed $digest, and the registry holds another digest"
done <"$tmp/pushed"
echo "build-smoke: ok, stead push"

mkdir -p "$repo/hosts/two/rootfs/etc/stead/caddy"
printf 'bad {\n' >"$repo/hosts/two/rootfs/etc/stead/caddy/bad.caddy"
fails "a host Caddy snippet that caddy adapt rejects" "Error: /usr/share/stead/caddy/Caddyfile:"

mkdir -p "$repo/hosts/two/rootfs/etc/systemd/system"
printf '[Service]\nExecStart=/usr/bin/true\nBogus=1\n' >"$repo/hosts/two/rootfs/etc/systemd/system/bad.service"
fails "a host unit that systemd-analyze warns about" "stead: host two: "
podman image exists "$one" || fail "host two failed, and host one has no image"
! podman image exists "$two" || fail "host two failed, and its old image is still there"

mkdir -p "$repo/hosts/two/rootfs/etc/systemd/system/web.service.d"
printf '[Service]\nMemoryMx=1G\n' >"$repo/hosts/two/rootfs/etc/systemd/system/web.service.d/50.conf"
fails "a host's drop-in with a misspelt key for an app's service" "Unknown key 'MemoryMx'"

mkdir -p "$repo/hosts/two/rootfs/root"
echo "note" >"$repo/hosts/two/rootfs/root/note"
# Podman 5.7 fails at ADD before stead's own check. grep -F takes each line as a pattern, so either message passes.
fails "a host file under /root" "stead: /root/note is under /var"$'\n'"open /root/note: no such file or directory"

# podman.service is disabled, for which systemctl is-enabled exits 1 as for a masked unit.
mkdir -p "$repo/images/app/rootfs/etc/systemd/system/podman.service.d"
printf '[Service]\nBogus=1\n' >"$repo/images/app/rootfs/etc/systemd/system/podman.service.d/bad.conf"
fails "a drop-in for a disabled unit that systemd-analyze warns about" "Unknown key 'Bogus'"

echo "RUN dnf -y remove greenboot" >>"$repo/layers/base/Containerfile"
fails "a fragment that removes greenboot" "greenboot-healthcheck.service does not exist"

echo "update: nonsense" >>"$repo/images/app/image.yml"
fails "an update time that is no calendar value" "update: Failed to parse calendar specification 'nonsense'"

printf 'quadlet:\n  Container: ["Bogus=1"]\n' >>"$repo/images/app/apps/web.yml"
fails "a raw quadlet key that quadlet rejects" "unsupported key 'Bogus'"

printf 'quadlet:\n  Service: ["Memroy=1"]\n' >>"$repo/images/app/apps/web.yml"
fails "a raw Service key that systemd ignores" "Unknown key 'Memroy'"

printf 'quadlet:\n  Unit: ["Requires=smoke-missing.service"]\n' >>"$repo/images/app/apps/web.yml"
if ! build; then
	tail -n 40 "$tmp/log" "$tmp/report" >&2
	fail "an app that requires a unit missing from the image does not build"
fi
echo "build-smoke: ok, an app may require a unit missing from the image"

echo "build-smoke: passed in $((SECONDS - start)) s"
