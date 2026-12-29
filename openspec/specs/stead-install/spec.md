# stead-install Specification

## Purpose
`stead install <host>` builds and pushes the image of one host, then prints the steps that put it on a machine that runs another Linux with podman, in one reboot. With `--skip-push` it only prints the steps, for an image that is already pushed. The steps run as root on that machine. The host keeps the machine's own SSH host key, so its `ssh_host_key` in `host.yml` is that machine's key: `ssh-keyscan -t ed25519 <machine> 2>/dev/null | grep -v '^#' | cut -d' ' -f2-`. stead makes no host key, and no private key leaves the machine. Installing over a system that already runs bootc is not part of it: such a host moves with `bootc switch`.

## Requirements
### Requirement: Install builds and pushes one host
`stead install <host>` SHALL build the shared image of the host's image and the image of that one host as `stead build` does, removing the tags of the image's other hosts first. It SHALL then push that host as `stead push` does. Before it removes tags or builds, it SHALL refuse a host that is not a test host at the tip of the release branch when the stead folder at HEAD differs from that tip by `stead push`'s rule. When the build or the push does not succeed, it SHALL print no steps and exit 1.

#### Scenario: Install builds only its host
- **WHEN** image `web` has the hosts `web1` and `web1-test`, and the user runs `stead install web1` on the tip of the release branch
- **THEN** stead removes `registry.example.com/stead/web:web1` and `registry.example.com/stead/web:web1-test`, builds `localhost/stead/web:shared` and `registry.example.com/stead/web:web1` only, and pushes `web1`

#### Scenario: Install from a commit whose stead folder differs from the tip
- **WHEN** the user runs `stead install web1` on a commit whose stead folder differs from the tip of the release branch
- **THEN** stead runs no podman command, prints no steps and exits 1

#### Scenario: Install a test host from a branch commit
- **WHEN** `hosts/web1-test/host.yml` sets `test_host: true` at the tip of the release branch, and the user runs `stead install web1-test` on a commit on branch `topic`
- **THEN** stead builds and pushes `web1-test` and prints the steps

### Requirement: Install checks the registry login first
Before it removes tags or builds, `stead install <host>` SHALL refuse the host when podman holds no login that the registry of the image's address accepts: it builds nothing, prints no steps and exits 1. It SHALL NOT refuse a stored identity token, because podman cannot test one before the push.

#### Scenario: Install with no registry login
- **WHEN** podman has no working login for `registry.example.com/stead/web`, and the user runs `stead install web1`
- **THEN** stead removes no tag, builds nothing, prints `stead: web1: not installed: podman has no login that registry.example.com accepts; run podman login registry.example.com` and exits 1

#### Scenario: Install with an identity token as the registry login
- **WHEN** podman's login for `registry.example.com/stead/web` is an identity token, and the user runs `stead install web1` on the tip of the release branch
- **THEN** stead builds and pushes `web1` and prints the steps

### Requirement: Install without a build
`stead install --skip-push <host>` SHALL print the steps for the image that the registry already holds, and SHALL neither build, push nor run podman. It SHALL refuse a host as `stead install` does when the stead folder at HEAD differs from the tip of the release branch, and SHALL refuse every host, test hosts too, when the stead folder has uncommitted changes or untracked files. It SHALL NOT check the image in the registry.

#### Scenario: Install an image that is already pushed
- **WHEN** the user runs `stead install --skip-push db1` on the tip of the release branch
- **THEN** stead runs no podman command, prints the steps that `stead install db1` prints and exits 0

#### Scenario: Skip the push with uncommitted changes
- **WHEN** `README.md` in the stead folder has an uncommitted change, and the user runs `stead install --skip-push web1`
- **THEN** stead prints `stead: web1: not installed: the stead folder has uncommitted changes or untracked files`, prints no steps and exits 1

### Requirement: Printed install steps
stead SHALL print numbered steps to run as root on the machine: `podman login` unless `image.yml` sets `public: true`; `bootc install to-existing-root` of `<address>:<host>` in a privileged `podman run` on the machine's own network, which stops when `/boot` is an on-demand mount or FAT, and unless the machine's SSH host key is `ssh_host_key` and root has an SSH key without `command=`; a copy of that host key into the new system; one reboot; the checks after it. It SHALL print no private key.

#### Scenario: Install steps for a private registry
- **WHEN** `images/db/image.yml` has `address: registry.example.com/stead/db` and does not set `public: true`, and the user runs `stead install db1`
- **THEN** the steps start with `podman login --authfile /etc/ostree/auth.json registry.example.com`, and the install runs `podman run --rm --authfile /etc/ostree/auth.json --privileged --network=host …`

#### Scenario: Install steps for a public registry
- **WHEN** `images/web/image.yml` sets `public: true`, and the user runs `stead install web1`
- **THEN** the steps hold no `podman login` and no `--authfile`

#### Scenario: Install on a machine with another SSH host key
- **WHEN** `hosts/db1/host.yml` has `ssh_host_key: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFwntfzq/fuebz6OYBwyjFlkfQV6xYyz6dd2Zpu4on0F root@db1`, and the machine's `/etc/ssh/ssh_host_ed25519_key.pub` holds another key
- **THEN** the install step that `stead install db1` prints runs no `bootc install`, prints `stopped: this machine's SSH host key is not ssh_host_key in hosts/db1/host.yml; run ssh-keyscan -t ed25519 <address> and put its key there, then run stead build and stead install again` and fails

#### Scenario: Install on a machine with an on-demand or FAT /boot
- **WHEN** the machine's `/proc/self/mounts` holds the line `/dev/vda1 /boot vfat rw,relatime 0 0`, and its SSH host key is the `ssh_host_key` of `db1`
- **THEN** the install step that `stead install db1` prints runs no `bootc install`, prints `stopped: /boot is an on-demand mount or a FAT partition, and the install can empty it and then fail. A FAT /boot cannot take this install. For any other, give /boot a line in /etc/fstab with neither x-systemd.automount nor noauto, reboot this machine, then run this step again` and fails
