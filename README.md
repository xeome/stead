# stead

[![CI](https://github.com/xeome/stead/actions/workflows/ci.yml/badge.svg)](https://github.com/xeome/stead/actions/workflows/ci.yml)

stead turns a git repo of YAML files into bootable host images. Each host runs [Fedora bootc](https://docs.fedoraproject.org/en-US/bootc/), and its apps run as Podman Quadlets. Each host updates itself from your registry and rolls back when a new image fails its health checks.

> [!WARNING]
> stead is alpha software. It already runs real hosts, but the repo format, the commands and the defaults can still change, and a minor release can break your repo with no alias for an old key. Pin the version, read the release notes before you upgrade, and try changes on a test host first.

## How it works

- **One repo describes the fleet.** `images/` holds the images and their apps, `hosts/` holds the machines, and `layers/` and `plugins/` hold shared parts.
- **One image per host.** `stead build` builds one shared image per image and a thin image per host on top of it. The app images are pinned by digest, so a host gets exactly what was built.
- **Secrets are encrypted to each host.** Secrets are [sops](https://github.com/getsops/sops) files, encrypted to the host's SSH host key and your own age key. The host decrypts them at boot.
- **Only the release branch ships.** `stead push` refuses an image that was not built from the tip of the release branch on origin. Only a host marked `test_host: true` skips this check.
- **Hosts update themselves.** At the update time you set, a host downloads its new image and reboots into it. [greenboot](https://github.com/fedora-iot/greenboot-rs) checks the apps after the reboot. When the new image fails that check as an update, the host goes back to its old image and does not apply the new one again. A new kernel that does not start at all [does not go back yet](https://github.com/fedora-iot/greenboot-rs/issues/232).
- **CI does the routine work.** A GitHub Action checks, builds and pushes on a schedule, and scans the images for known-exploited vulnerabilities.

## Requirements

On the machine that builds:

- git
- podman 5.1 or newer
- skopeo
- age, for `stead init`
- sops, when you have secrets. Use sops 3.12 or newer with a key from age-keygen 1.4.
- systemd-analyze (optional), which `stead check` uses to check update times

For each host, you need a Linux machine that you can reach as root over SSH. stead installs over the running system, and the install erases the machine's current system.

## Install

Download a release archive for linux/amd64 or linux/arm64 from [Releases](https://github.com/xeome/stead/releases), or install with Go:

```text
go install github.com/xeome/stead/cmd/stead@latest
```

Releases after v0.2.5 are locked, so you can check that a downloaded archive is the published one with `gh release verify-asset v<version> <archive> -R xeome/stead`.

## Quickstart

1. Start a repo. `stead init` writes `stead.yml` with your age key as the editor key, and makes a key if you have none. It also writes two GitHub workflows, `build.yml` and `scan.yml`. Use `--no-ci` if you don't want them.

```text
git init infra && cd infra
stead init
```

2. Add an image. `update` is when hosts of this image update and reboot. `public: true` means hosts pull without a login. See [Security](#security) before you use it.

```yaml
# images/web/image.yml
address: registry.example.com/stead/web
fedora: 44
public: true
update: Sun 04:00
```

3. Add an app. `host_port` binds 127.0.0.1 only. Use `publish:` to expose a port on another address, such as `0.0.0.0:443:8443`.

```yaml
# images/web/apps/web.yml
image: registry.example.com/web:1
port: 80
host_port: 8080
memory: 256M
```

stead drops all capabilities, so some images need more keys to start. `command`, `user`, `cap_add` (`ALL` passes with a warning) and `tmpfs` are named as in Docker Compose. `command` takes only a string, and its `$` and `%` reach the container as written.

4. Add a host. `ssh_host_key` is the machine's SSH host key. This prints it in the form that `host.yml` wants:

```text
ssh-keyscan -t ed25519 <machine> | awk '!/^#/ {print $2, $3}'
```

```yaml
# hosts/web1/host.yml
image: web
hostname: web1.example.com
ssh_host_key: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOF85hyu/XRV//HL7LRji1wEWTgC8uDU0xhYe7N7IjEX root@web1
```

5. Check, commit and push. stead treats origin's default branch as the release branch, unless `stead.yml` sets `release_branch`.

```text
stead check
git add -A && git commit -m "Add web1"
git remote add origin git@example.com:you/infra.git
git push -u origin HEAD
```

6. Install the host. `stead install` builds and pushes the host's image, then prints the commands to run as root on the machine.

```text
podman login registry.example.com
stead install web1
```

If CI has already pushed the image, `stead install --skip-push web1` prints the same commands without building or pushing. It does not check that the registry holds the current image.

To add a secret, run `stead secret edit <host> <name>`. For a private registry, drop `public: true` and add a `registry` secret that holds `REGISTRY_USER` and `REGISTRY_TOKEN`.

## Try an image in a local VM

`stead vm run` boots the images of one or more test hosts as local VMs, runs your command against them, removes everything and exits with the command's exit code. It takes only hosts with `test_host: true`, because a VM runs the host's real apps with its real secrets.

```text
stead build web
stead vm run --host-key web1-test="$HOME/web1-test.key" web1-test -- ./tests/smoke.sh
```

`--host-key` gives the private half of the host's `ssh_host_key`, which the VM needs to decrypt its secrets. A host with no `ssh_host_key` needs no flag. Use `-- bash` to look around by hand. The command starts once root's SSH answers on every VM, which can be before the apps are up, and gets two variables:

| Variable | Use |
| --- | --- |
| `STEAD_VM_SSH_CONFIG` | An ssh config in which each host's folder name is its VM: `ssh -F "$STEAD_VM_SSH_CONFIG" web1-test systemctl is-active web.service` |
| `STEAD_VM_REGISTRY` | A local registry, which the VMs pull their host images from. To test an update, push a second image there and start `stead-update.service` on the VM: `podman push --tls-verify=false <image> "$STEAD_VM_REGISTRY/stead/web:web1-test"` |

SSH reaches the VM through the network card `enp0s2`, which gets 10.0.2.15 by DHCP. So a host with fixed network settings must leave that card on DHCP. `--qemu-args` adds other cards. For example, these join two VMs in a network of their own, with a different `mac` for each VM:

```text
stead vm run \
  --qemu-args web1-test="-netdev socket,id=lab,mcast=230.0.0.77:17077,localaddr=127.0.0.1 -device virtio-net-pci,netdev=lab,addr=0x10,mac=52:54:00:00:00:01" \
  --qemu-args web2-test="-netdev socket,id=lab,mcast=230.0.0.77:17077,localaddr=127.0.0.1 -device virtio-net-pci,netdev=lab,addr=0x10,mac=52:54:00:00:00:02" \
  web1-test web2-test -- ./tests/lab.sh
```

It needs linux/amd64 with `/dev/kvm`, qemu, OVMF firmware, mtools and openssh, 4 GB of memory per VM, and room in `/var/tmp`. The first run downloads a 600 MB Fedora cloud disk to `~/.cache/stead-vm`. After `kill -9` of stead, the VMs are gone, but remove the `stead-vm-<pid>` container and the `/var/tmp/stead-vm-<pid>-*` folder yourself. See [stead-vm](openspec/specs/stead-vm/spec.md) for the details.

## Repo layout

| Path | Reference |
| --- | --- |
| `stead.yml` | [stead-yml](openspec/specs/stead-yml/spec.md) |
| `images/<image>/image.yml` | [image-yml](openspec/specs/image-yml/spec.md) |
| `images/<image>/apps/<app>.yml`, `layers/<layer>/apps/<app>.yml` | [app-format](openspec/specs/app-format/spec.md) |
| `hosts/<host>/host.yml` | [host-yml](openspec/specs/host-yml/spec.md) |
| `hosts/<host>/secrets/<name>.env.sops` | [stead-secret](openspec/specs/stead-secret/spec.md) |
| `plugins/<plugin>/` | [plugins](openspec/specs/plugins/spec.md), [caddy](openspec/specs/caddy/spec.md) |
| `layers/`, `rootfs/` | [repo-layout](openspec/specs/repo-layout/spec.md), [image-content](openspec/specs/image-content/spec.md) |

The specs in [openspec/specs](openspec/specs) are the full reference for every file and command.

## GitHub Action

`stead init` writes two workflows that use the action `xeome/stead@v<version>`. `build.yml` checks, builds and pushes every host, and needs `packages: write`. `scan.yml` scans the images and needs `packages: read`. Scheduled runs build the tip of the release branch.

| Input | Default | Use |
| --- | --- | --- |
| `scan` | `false` | Scan the images for known-exploited vulnerabilities, instead of building and pushing. |
| `test` | `""` | A bash command to run before `stead check`. If it fails, nothing is built. It gets the registry password as `STEAD_PASSWORD`. |
| `username` | `${{ github.actor }}` | The registry username. |
| `password` | `${{ github.token }}` | The registry password or token. |

All images must use one registry, because the action logs in to one registry. See [stead-ci](openspec/specs/stead-ci/spec.md) for the details.

## Updates and rollback

Every change reaches a host as a new image and a reboot, including a one-line config change. This is how bootc works, and it means each host always runs a whole image that was built and tested as one unit.

Today, every host of an image updates at the same `update` time. stead doesn't stagger hosts yet, so give hosts that must not reboot together different images, or leave `update` unset and roll out by hand.

### What the boot check covers

After each boot, greenboot checks that the apps and the units of plugins with `check` are up. What a failure does depends on whether the host is trying an update:

- **The first boots of a new image.** The host tries the image up to four times, then goes back to the old image. The first failed try already lists the image in `/var/lib/stead/bad-digests`, and it stays listed when a later try passes.
- **Any other boot, including the first one after an install.** There is no update to undo, so the host stays up and sends one `warning` [alert](#get-alerts). An alert script that reacts only to `red` misses it.

An app or a plugin with `rollback: false` never undoes an update. When it fails, the host only sends a `warning`.

After a boot that tried an update, an active `greenboot-healthcheck.service` and the GREEN message at login prove that the apps with rollback came up. After any other boot they say nothing about the apps. To test an app, ask for its own unit, such as `systemctl is-active web.service`.

### Require more than the apps

The boot check does not test logins, SSH or the network, because hosts are reached in different ways. There are two ways to require more before an update counts as good.

To require a unit, list it in a plugin. It acts like an app: a failure undoes an update, and sends an alert on any other boot. Put this in the plugin:

```text
# plugins/remote-login/plugin.yml
check: [sshd.service]
```

Then turn the plugin on by adding these lines to the image's `image.yml`. If the file already has `plugins:`, add only the last line, below it:

```text
# images/web/image.yml
plugins:
  remote-login: {}
```

The build enables the unit, so the image must hold it. The same works for `tailscaled.service` once the image installs Tailscale.

To require anything else, add an executable script. This one runs after the check of the apps. It fails an update when `/run/nologin` still keeps users other than root from logging in five minutes after the script starts:

```text
#!/bin/bash
# images/web/rootfs/usr/lib/greenboot/check/required.d/60-login.sh
/usr/libexec/stead/settled && exit 0
timeout 300 bash -c 'while [ -e /run/nologin ]; do sleep 2; done' && exit 0
echo "users other than root still cannot log in: /run/nologin exists" >&2
exit 1
```

`settled` exits 0 only when the host is surely not trying an update. Without that line, a failure on a normal boot also reboots the host up to three times.

### When a host went back or stayed on its old image

Run these as root on the host:

```text
bootc status                                    # the image that runs now
journalctl -u greenboot-healthcheck.service     # the boot checks of each boot, and which one failed
journalctl -u stead-update.service              # what the updater did, and why it did not apply an image
cat /var/lib/stead/bad-digests                  # the images that failed their boot checks as an update on this host
```

The updater skips every image in `bad-digests`. If the image was not at fault, remove its line, then start the update by hand:

```text
sed -i '/^sha256:<digest>$/d' /var/lib/stead/bad-digests
systemctl start --no-block stead-update
```

Without `--no-block` the command ends with an error, because the reboot into the new image stops it.

### Get alerts

To get a message when a boot check or the updater fails, put an executable script in `rootfs/usr/lib/stead/alert.d/` of a layer, an image or a host. The host runs it with two arguments, `red` or `warning` and a title, and with the failures or the last log lines on stdin. It gets `red` when an update or a required script of your own fails the boot check. It gets `warning` when an app or a plugin's unit fails with no update to undo or with `rollback: false`, and when the updater fails. See [host-files](openspec/specs/host-files/spec.md) for the details.

## Security

- Secrets in an image are encrypted, but the image holds everything else in plain text: app configs, env files, and the host names, which are the image tags. With `public: true`, anyone who can reach the registry can read all of that.
- A secret is only as safe as the host's SSH host key. Old images keep old encrypted copies, so after a host key leaks, rotate the secrets themselves, not only the key.
- A secret that an app gets as a file is also stored on the host's disk, unencrypted and readable only by root, because podman keeps it there.

## Updating app images

`stead update` looks up the current digest of each app image and writes it behind the tag, such as `image: registry.example.com/web:1@sha256:…`, so that Git shows which version a host gets. It changes nothing else in the file and never moves to a newer tag. An image that names only a digest keeps it. An image with neither a tag nor a digest gets `:latest`.

```text
stead update web
git diff
```

Without a name it updates every app of the repo. A pinned app gets no fixes until you run `stead update` again and push the new image. An app without a digest gets the digest that its tag has when `stead build` runs. See [stead-update](openspec/specs/stead-update/spec.md) for the details.

## Upgrading stead

`stead check` fails when `version` in `stead.yml` doesn't match the CLI. To upgrade, change `version` and both `uses: xeome/stead@v<version>` lines in one commit. While stead is in 0.x, a minor release can rename keys, so read the [release notes](https://github.com/xeome/stead/releases) first.

## Commands

```text
$ stead help
usage: stead <command> [arguments]

  stead init [--no-ci] [dir]       Start a stead repo in dir, by default the current folder: stead.yml and, unless --no-ci, the GitHub workflows build.yml and scan.yml.
  stead check [--fix] [dir]        Check the stead repo in dir, by default the current folder. --fix first encrypts each secret file to the host key and the editor keys.
  stead build [image...]           Build the shared image and the host images of each image, by default of every image.
  stead update [app...]            Write the current digest of each app image into the app files, by default of every app.
  stead push [image [host...]]     Push the host images that match the tip of the release branch, by default of every host.
  stead install [--skip-push] <host> Build and push the image of host, then print the steps that install it on a machine. --skip-push only prints the steps, for an image that is already pushed.
  stead vm run [--host-key <host>=<file>]... [--qemu-args <host>=<args>]... <host>... -- <command> [args...] Boot the images of test hosts in local VMs, run command against them, remove the VMs and exit with the command's exit code.
  stead secret edit <host> <name>  Edit hosts/<host>/secrets/<name>.env.sops with sops.
  stead version                    Print the version, then the revision the CLI was built from.
  stead release-tip                Print the commit of the release branch on origin that stead push compares images against.
  stead help [command]             Print the commands, or the usage of one command.

exit codes: 0 ok, 1 failure, 2 usage
```

When `stead push` refuses a host, it prints the reason. [stead-push](openspec/specs/stead-push/spec.md) lists each reason and its fix.

## License

[Apache License 2.0](LICENSE)
