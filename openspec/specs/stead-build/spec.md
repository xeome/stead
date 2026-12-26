# stead-build Specification

## Purpose
`stead build [image...]` builds the images of a stead repo on the build machine with podman: one shared image per image, and on top of it one thin image per host, ready to push. This spec states what the build runs, what the images hold, which checks fail a build and what stead prints. The `Containerfile` of a layer or an image is a fragment, which the shared build runs after the files of that level. A fragment is for packages, symlinks, SELinux contexts and users. It is not for `FROM` or `ENTRYPOINT`, for removing podman, greenboot or bootc, or for changing a file that stead writes. A `FROM` goes in a plugin's `build.Containerfile`, whose stage comes before the final `FROM`. The files, packages, build stages and build checks of the plugins that ship are part of it, as the plugins spec states. Pushing and installing an image, and a build for another architecture, are not part of it.

## Requirements
### Requirement: Check before build
`stead build` SHALL first run every check of `stead check` on the repo in the current folder. On a failure it SHALL print the failures as `stead check` does, run no podman command and exit 1. With no argument it SHALL build every image of the repo, and with arguments only the images they name, each once. A name that is not an image of the repo SHALL fail before any podman command.

#### Scenario: Failing check stops the build
- **WHEN** the user runs `stead build` and `hosts/db1/host.yml` has no `hostname`
- **THEN** stead prints `hosts/db1/host.yml:1: hostname: required`, runs no podman command and exits 1

#### Scenario: Image named twice builds once
- **WHEN** the user runs `stead build db db`
- **THEN** stead builds `localhost/stead/db:shared` and the image of host `db1` once

#### Scenario: Build without an argument
- **WHEN** the user runs `stead build` on a repo with the images `db` and `web`
- **THEN** stead builds `localhost/stead/db:shared` and `localhost/stead/web:shared`, and the images of their hosts

### Requirement: Shared image and host images
For each image stead SHALL run `podman build --pull=newer` of a shared image that starts `FROM quay.io/fedora/fedora-bootc:<fedora>`, tagged `localhost/stead/<image>:shared`. It SHALL then build one image per host of that image, `FROM` the image ID of that shared build, tagged `<address>:<host>`. stead SHALL name no platform, so every image is for the architecture of the build machine. For each image it built, stead SHALL print the name of the image or host, the tag and the image ID.

#### Scenario: Host images on the shared image
- **WHEN** the user runs `stead build web`, `images/web/image.yml` has `address: registry.example.com/stead/web` and `fedora: 44`, and the hosts of `web` are `web1` and `web1-test`
- **THEN** podman builds `localhost/stead/web:shared` from `quay.io/fedora/fedora-bootc:44`, then `registry.example.com/stead/web:web1` and `registry.example.com/stead/web:web1-test`, each `FROM` the image ID of the shared build

### Requirement: App images pinned by skopeo
stead SHALL pin every app image that the app file gives without a digest to the digest that `skopeo inspect --no-tags --format {{.Digest}} docker://<image>` prints, with the registry login of the user who runs the build. When skopeo fails, the build of that image SHALL fail with the image's name and the last line that skopeo printed. When `skopeo` is not on `PATH`, `stead build` SHALL print one line that names skopeo, run no podman command and exit 1.

#### Scenario: App image pinned to its digest
- **WHEN** app `y` of image `web` sets `image: registry.example.com/y:1`, and skopeo prints `sha256:aaaa…` for `docker://registry.example.com/y:1`
- **THEN** `y.container` holds `Image=registry.example.com/y@sha256:aaaa…`

#### Scenario: skopeo cannot reach the image
- **WHEN** skopeo exits 1 for `docker://registry.example.com/y:1`, and its last line is `manifest unknown`
- **THEN** the failure names `registry.example.com/y:1` and ends in `manifest unknown`

#### Scenario: skopeo is not installed
- **WHEN** the user runs `stead build` and `PATH` holds no `skopeo`
- **THEN** stead prints one line to stderr that names `skopeo`, runs no podman command and exits 1

### Requirement: App image given with a digest
An app image that the app file gives with a digest SHALL be looked up by its name and that digest, without the tag, and SHALL be pinned to the digest of the app file. When the registry does not have that digest, the failure SHALL name the app file and say to run `stead update <app>`, or, for an image without a tag, to write a tag or another digest in the app file. Any other failure, such as a failed login or a registry that is down, SHALL give neither advice, whatever a mirror answers.

#### Scenario: App image given with a digest
- **WHEN** app `y` of image `web` sets `image: registry.example.com/y:1@sha256:bbbb…`, and skopeo finds `docker://registry.example.com/y@sha256:bbbb…`
- **THEN** `y.container` holds `Image=registry.example.com/y@sha256:bbbb…`

#### Scenario: Digest that the registry no longer has
- **WHEN** `images/web/apps/y.yml` sets `image: registry.example.com/y:1@sha256:bbbb…`, and skopeo exits 1 for `docker://registry.example.com/y@sha256:bbbb…` with `manifest unknown`
- **THEN** the build of `web` fails, and the failure names `images/web/apps/y.yml` and says to run `stead update y`

#### Scenario: Digest without a tag that the registry no longer has
- **WHEN** `images/web/apps/y.yml` sets `image: registry.example.com/y@sha256:bbbb…`, and skopeo exits 1 for `docker://registry.example.com/y@sha256:bbbb…` with `manifest unknown`
- **THEN** the build of `web` fails, and the failure names `images/web/apps/y.yml` and says to write a tag or another digest in the app file

### Requirement: Podman version
After the checks of `stead check` and the `skopeo` lookup, before any other podman command, `stead build` SHALL run `podman version --format {{.Client.Version}}`. When that version, less a suffix such as `-dev`, is older than 5.1.0, stead SHALL print `stead: podman <version> is too old; stead needs podman 5.1.0 or newer` to stderr, run no other podman command and exit 1. Older podman blanks every shell variable that is not an `ARG` or `ENV` in an unquoted `RUN <<EOF`, or cannot parse heredocs.

#### Scenario: podman older than 5.1.0
- **WHEN** the user runs `stead build` and `podman version` prints `5.0.3`
- **THEN** stead prints `stead: podman 5.0.3 is too old; stead needs podman 5.1.0 or newer` to stderr, runs no other podman command and exits 1

### Requirement: Packages of the shared image
The shared image SHALL hold greenboot from Fedora's packages, without `greenboot-default-health-checks`, and sops 3.13.3 as `/usr/bin/sops`. The build SHALL download sops from its release for the architecture of the build machine, amd64 or arm64. It SHALL fail when the sha256 of the download is not the one of that release, and on any other architecture.

#### Scenario: Shared image holds greenboot and sops
- **WHEN** the shared build runs on an `x86_64` machine
- **THEN** it installs `greenboot` with dnf, downloads `sops-v3.13.3.linux.amd64` to `/usr/bin/sops` and checks it against `e5bec3346a873ae91d871550f3e698c1aad962aff462a080e40f25fde17fef6b`

#### Scenario: sops on an arm64 build machine
- **WHEN** the shared build runs on an `aarch64` machine
- **THEN** it downloads `sops-v3.13.3.linux.arm64` and checks it against `53b0abacd38ef1b12a66d6c100956691b9cefce018d91f81e73ddf7438b94d77`

### Requirement: On-demand /boot
The shared build SHALL mask `boot.automount` with a symlink to `/dev/null` at `/usr/lib/systemd/system/boot.automount` before it adds any level's files, so that the automount that systemd makes by itself for a `/boot` without an fstab line never unmounts an idle `/boot` while a boot check runs or an update waits for the reboot. A file that a `rootfs/` holds at that path SHALL replace the symlink. The unit report SHALL have no line for this mask.

#### Scenario: On-demand /boot is masked in the shared image
- **WHEN** no `rootfs/` of image `web` holds a file for `boot.automount`
- **THEN** in the shared image `systemctl is-enabled boot.automount` prints `masked`, and stead prints no line for `boot.automount`

#### Scenario: Layer with its own boot.automount
- **WHEN** layer `base` holds `rootfs/usr/lib/systemd/system/boot.automount` as a unit file with an `[Install]` section
- **THEN** the shared image holds the unit file of the layer, and stead prints `web: boot.automount on: rootfs/ unit with [Install]`

### Requirement: Levels and fragments
After the packages the shared image SHALL hold stead's host files, and then each level in build order: the plugins that ship, by name, then the layers in import order, then the image. For each level the build SHALL add the level's files and then run its fragment as written. The build SHALL enable or disable no unit and run no check before the last level.

#### Scenario: Fragment after its level's files
- **WHEN** image `web` lists plugin `ntfy`, which has no files, and imports layer `base`, which holds `rootfs/etc/motd` and a `Containerfile` with `RUN dnf -y install htop`, and `images/web/Containerfile` holds `RUN useradd -r app`
- **THEN** the shared build adds the host files, then `/etc/motd`, runs `RUN dnf -y install htop`, adds the files of image `web` and runs `RUN useradd -r app`, before it enables or disables a unit or runs a check

### Requirement: Files that stead adds
Every file that stead adds to an image SHALL be owned by root. A folder that the image already holds SHALL keep its mode and owner when stead adds a file below it, and a folder that is new SHALL get mode 755 and root. A host image SHALL add only the host's files to the shared image.

#### Scenario: Folder below a host file keeps its mode
- **WHEN** a fragment of image `web` runs `mkdir -m 0700 /usr/share/private`, and its host `web1` holds `rootfs/usr/share/private/note`
- **THEN** in the image of `web1` `/usr/share/private` has mode 700, and `/usr/share/private/note` is owned by root

#### Scenario: Host image adds only the host's files
- **WHEN** host `web1` has a `hostname`, two files in `secrets/` and no `rootfs/`
- **THEN** its build adds `/etc/hostname` and the two files under `/usr/share/stead/secrets/` to the shared image, and nothing else

### Requirement: Units
The shared build SHALL enable `stead-secrets.service` and `greenboot-healthcheck.service`, `stead-update.timer` when `image.yml` sets `update`, the check units of each plugin that ships, and every unit with an `[Install]` section that a `rootfs/` holds in `/usr/lib/systemd/system` or `/etc/systemd/system`. It SHALL disable `bootc-fetch-apply-updates.timer`. A host build SHALL enable such units of the host's `rootfs/`. A unit that cannot be enabled SHALL fail the build.
#### Scenario: rootfs unit with an Install section
- **WHEN** layer `base` of image `web` holds `rootfs/usr/lib/systemd/system/hello.service` with an `[Install]` section and `plain.service` without one
- **THEN** the shared build enables `hello.service` and not `plain.service`, and disables `bootc-fetch-apply-updates.timer`

### Requirement: Template units
A build SHALL enable a template unit with an `[Install]` section only when it sets `DefaultInstance=`, because `systemctl enable` refuses a template that names no instance. It SHALL NOT report the others as on.

#### Scenario: Template unit without a default instance
- **WHEN** layer `base` of image `web` holds `tmpl@.service` and `inst@.service` in `rootfs/usr/lib/systemd/system`, each with an `[Install]` section, and only `inst@.service` sets `DefaultInstance=main`
- **THEN** the shared build enables and reports `inst@.service` and not `tmpl@.service`, and passes

### Requirement: Later level replaces a unit
Where two levels hold the same path, the shared build SHALL enable, verify and report by the file of the later level only. So a unit that a later level replaces with a symlink to `/dev/null`, or with a file without `[Install]`, SHALL NOT be enabled.

#### Scenario: Later level masks a unit
- **WHEN** layer `base` of image `web` holds `rootfs/usr/lib/systemd/system/hello.service` with an `[Install]` section, and `images/web/rootfs/usr/lib/systemd/system/hello.service` is a symlink to `/dev/null`
- **THEN** the shared build neither enables nor verifies `hello.service`, and stead prints `web: hello.service off: masked in image web rootfs/`

### Requirement: Masked units
A `rootfs/` masks a unit with a symlink to `/dev/null` that has the unit's name, in `/etc/systemd/system`, or in `/usr/lib/systemd/system` when the first folder holds no file of that name. The shared build SHALL NOT enable, disable or, unless it is made by quadlet, verify a unit that its levels mask, stead's own units included, because systemd refuses a masked unit. It SHALL report the unit as off, once, with the reason `masked in layer <name> rootfs/` or `masked in image <name> rootfs/`.

#### Scenario: Unit masked through /etc
- **WHEN** layer `base` of image `web` holds `rootfs/usr/lib/systemd/system/hello.service` with an `[Install]` section, and `images/web/rootfs/etc/systemd/system/hello.service` is a symlink to `/dev/null`
- **THEN** the shared build neither enables nor verifies `hello.service`, passes, and stead prints `web: hello.service off: masked in image web rootfs/`

#### Scenario: Masked unit of stead's own
- **WHEN** `images/web/image.yml` sets `update`, and layer `base` holds `rootfs/etc/systemd/system/stead-update.timer` as a symlink to `/dev/null`
- **THEN** the shared build does not enable `stead-update.timer`, and stead prints `web: stead-update.timer off: masked in layer base rootfs/` and no other line for that unit

#### Scenario: Drop-in for a masked unit
- **WHEN** layer `base` holds `rootfs/etc/systemd/system/sshd.service` as a symlink to `/dev/null`, and image `web` holds `rootfs/etc/systemd/system/sshd.service.d/limits.conf`
- **THEN** the shared build does not verify `sshd.service`, and passes

### Requirement: Masked units of a host
A host build SHALL NOT enable or, unless it is made by quadlet, verify a unit that the host's `rootfs/` masks, and SHALL report it as off with the reason `masked in host rootfs/`.

#### Scenario: Host masks a unit
- **WHEN** host `db1` holds `rootfs/usr/lib/systemd/system/hello.service` with an `[Install]` section, and `rootfs/etc/systemd/system/hello.service` and `rootfs/etc/systemd/system/sshd.service` as symlinks to `/dev/null`
- **THEN** the build of `db1` enables and verifies no unit, and stead prints `db1: hello.service off: masked in host rootfs/` and `db1: sshd.service off: masked in host rootfs/`

### Requirement: Unit report
`stead build` SHALL print each unit that a build enables or disables, each unit that a `rootfs/` masks, and `stead-update.timer` when it is off, as `<image or host>: <unit> on: <reason>` or `<image or host>: <unit> off: <reason>`. The reason of a `rootfs/` unit SHALL be `rootfs/ unit with [Install]`.

#### Scenario: Build of an image without an update time
- **WHEN** the user runs `stead build db` and `images/db/image.yml` has no `update`
- **THEN** stead prints `db: stead-update.timer off: no update time in image.yml`, `db: stead-secrets.service on: runs at every boot` and `db: bootc-fetch-apply-updates.timer off: stead-update replaces it`

### Requirement: Data root label
The shared build SHALL give `data_root` and everything below it the SELinux label `container_file_t` with `semanage fcontext`, with each regular-expression character of `data_root` escaped, because an app's data folder is mounted without a relabel.

#### Scenario: Data root gets its SELinux label
- **WHEN** `images/web/image.yml` sets `data_root: /var/lib/appdata`
- **THEN** the shared build runs `semanage fcontext -a -t container_file_t '/var/lib/appdata(/.*)?'`

### Requirement: Quadlet check
After the last level the shared build SHALL run `/usr/libexec/podman/quadlet`, and SHALL fail when it exits non-zero or prints a warning about a unit. A host build SHALL run the same check, and the check of the next requirement, when the host's `rootfs/` holds a file in `/usr/share/containers/systemd` or `/etc/containers/systemd`, or in a `*.service.d` folder of `/etc/systemd/system` or `/usr/lib/systemd/system`.

#### Scenario: Raw quadlet key that quadlet rejects
- **WHEN** an app of image `web` has the raw `Container` line `Bogus=1`, and quadlet exits 1 with `unsupported key 'Bogus' in group 'Container'`
- **THEN** the shared build fails and prints that line

### Requirement: Services made from apps
The build SHALL run `systemd-analyze verify` on the services that quadlet makes, with the drop-ins that the image holds for them, and SHALL fail and print the line when it says `Unknown key` or `Unknown section`, because systemd ignores such a line on the host. Other output SHALL NOT fail the build, because an app may need a unit that only a host's `rootfs/` brings.

#### Scenario: Misspelt Service key of an app
- **WHEN** app `y` of image `web` has the raw `Service` line `Memroy=1`
- **THEN** the shared build fails and prints a line that holds `Unknown key 'Memroy' in section [Service], ignoring.`

#### Scenario: App that needs a unit missing from the image
- **WHEN** app `y` of image `web` has the raw `Unit` line `Requires=db.service`, and the image holds no `db.service`
- **THEN** the shared build passes

### Requirement: Unit verification
The shared build SHALL fail when `systemd-analyze verify` prints anything for one of stead's units, for a unit file of a `rootfs/`, or for a unit that a drop-in folder of either extends. A template unit SHALL be verified as its instance `x`. A unit that is a symlink, or that a `rootfs/` masks, SHALL NOT be verified, unless it is a service made by quadlet. For such a service only `Unknown key` and `Unknown section` fail. A host build SHALL verify the units of the host's `rootfs/` the same way.

#### Scenario: Masked unit is not verified
- **WHEN** layer `base` holds `rootfs/usr/lib/systemd/system/boot.automount` as a symlink to `/dev/null`, and `hello.service` beside it as a file
- **THEN** the shared build verifies `hello.service` and not `boot.automount`, and passes

#### Scenario: Host unit that systemd rejects
- **WHEN** host `db1` holds `rootfs/etc/systemd/system/hello.service`, and `systemd-analyze verify` prints `Unknown key 'Bogus' in section [Service], ignoring.` for it
- **THEN** the build of `db1` fails and prints that line

### Requirement: Drop-in without a unit file
A unit that a drop-in folder extends SHALL be verified only when the image holds a unit file for it, because `systemd-analyze verify` does not find a unit that a generator makes at boot. It SHALL NOT be verified when anything masks it in the image, because verify fails on a masked unit. A service made by quadlet is verified with its drop-ins, masked or not, but in a host build only when the host's `rootfs/` holds quadlets or a drop-in for a service.

#### Scenario: Drop-in for a unit that a generator makes
- **WHEN** image `web` holds `rootfs/etc/systemd/system/y.service.d/limits.conf` and `rootfs/etc/systemd/system/sshd.service.d/limits.conf`, and the image holds a unit file for `sshd.service` and none for `y.service`, the service of app `y`
- **THEN** the shared build verifies `sshd.service` by its name, checks the drop-in of `y.service` with the services made by quadlet, and passes

#### Scenario: Misspelt key in a host's drop-in for an app's service
- **WHEN** the only file in `rootfs/` of host `web1` is `etc/systemd/system/y.service.d/50.conf` with the line `MemoryMx=1G` under `[Service]`, and `y` is an app of its image
- **THEN** the build of `web1` fails and prints a line that holds `Unknown key 'MemoryMx' in section [Service], ignoring.`

#### Scenario: Drop-in for a unit that the image masks
- **WHEN** layer `base` holds `rootfs/usr/lib/systemd/system/boot.automount.d/50.conf` and `rootfs/usr/lib/systemd/system/sshd.service.d/limits.conf`, and no `rootfs/` holds a file for `boot.automount` itself
- **THEN** the shared build verifies `sshd.service` and not `boot.automount`, and passes

### Requirement: Files under /var
A build SHALL fail when a `rootfs/` file is under `/var` in the image, because bootc fills `/var` only when it installs a host, so the file would never change again. The build SHALL resolve only the folder of the file. So a symlink that points into `/var` passes, and a file below a folder that is a symlink into `/var`, such as `/root`, fails.

#### Scenario: Host file under /var
- **WHEN** host `db1` holds `rootfs/var/seed`
- **THEN** the build of `db1` fails with `stead: /var/seed is under /var, which bootc fills only when it installs a host`

#### Scenario: Symlink that points into /var
- **WHEN** host `db1` holds `rootfs/etc/x`, a symlink to `/var/lib/x`
- **THEN** the build of `db1` passes, and `/etc/x` in its image is that symlink

### Requirement: Lint and package check
The last steps of the shared build SHALL be `bootc container lint` and then `rpm -q podman greenboot bootc`. The build SHALL fail when lint reports an error or a package is missing. It SHALL print a lint warning and go on. A host build SHALL run neither.

#### Scenario: Lint warning is printed
- **WHEN** `bootc container lint` prints `Lint warning: var-log: Found non-empty logfile` and exits 0
- **THEN** the build prints the warning and goes on to `rpm -q podman greenboot bootc`

#### Scenario: Lint error fails the build
- **WHEN** `bootc container lint` prints `Failed lint: etc-usretc: Found /usr/etc` and exits 1
- **THEN** the shared build fails and does not run `rpm -q`

#### Scenario: Missing package fails the build
- **WHEN** `rpm -q podman greenboot bootc` prints `package greenboot is not installed` and exits 1
- **THEN** the shared build fails

### Requirement: Source tree
When the repo's folder is a git tree with no changed and no untracked file, stead SHALL build from the files of the `HEAD` commit, so that a file that git ignores is in no image, and SHALL label every image `org.opencontainers.image.revision=<commit>`. Otherwise stead SHALL build from the working tree, set no revision label, and print one line to stderr that says the images carry no revision and `stead push` refuses them. When Git cannot read the folder, Git's error SHALL come first.

#### Scenario: Clean tree builds from the commit
- **WHEN** the repo is committed with nothing changed, and `.gitignore` names `local.conf`, which exists as `images/web/rootfs/etc/local.conf`
- **THEN** the shared image and each host image carry `org.opencontainers.image.revision` with the commit, and the shared image holds no `/etc/local.conf`

#### Scenario: Untracked file makes the build unlabelled
- **WHEN** the repo is committed and then gets the untracked file `images/web/rootfs/etc/issue`
- **THEN** stead prints one line to stderr that says the images carry no revision and `stead push` refuses them, the shared image holds `/etc/issue`, and no image carries a revision label

#### Scenario: Folder that Git refuses
- **WHEN** the repo's folder belongs to another user, so `git status` fails with `fatal: detected dubious ownership in repository`
- **THEN** stead prints that error to stderr, then `stead: git cannot read this folder: building the working tree, so the images carry no revision and stead push refuses them`, and builds

### Requirement: Stopped build
When stead gets SIGINT, SIGTERM or SIGHUP during `stead build` or the build part of `stead install`, it SHALL end the running podman and wait for it, build no other image, remove every temporary folder that it made and exit 1. It SHALL kill a podman that does not end within 5 seconds, and another signal SHALL NOT end the wait. Images that were finished SHALL stay.

#### Scenario: SIGTERM to stead alone
- **WHEN** `stead build web` builds the image of host `web1`, and only stead gets SIGTERM
- **THEN** podman ends, stead builds no image of host `web1-test`, leaves no folder of its own in `$TMPDIR` and exits 1

#### Scenario: Install stopped while it builds
- **WHEN** stead gets SIGTERM while `stead install web1` builds the image of `web1`
- **THEN** stead pushes nothing, leaves no folder of its own in `$TMPDIR` and exits 1

### Requirement: CLI labels
Every image SHALL carry the labels `stead.cli.revision` and `stead.cli.modified`: the commit that the CLI was built from, and `true` when its tree had a change. A CLI whose build sets `main.commit` SHALL report that commit and `false`. A CLI that knows no commit SHALL report `unknown` and `true`.

#### Scenario: CLI built with a commit
- **WHEN** the CLI was built with `-ldflags "-X main.commit=abc123"`
- **THEN** every image carries `stead.cli.revision=abc123` and `stead.cli.modified=false`

### Requirement: Host tags and failed hosts
Before it pins an app image or builds the shared image, stead SHALL delete the local tag `<address>:<host>` of every host of the image, so that a host whose build fails keeps no image of an earlier build. When the build of a host fails, or its files fail a check, stead SHALL name the host on stderr, still build the other hosts, and exit 1. When the shared build fails, stead SHALL build no host of that image, still build the other images, and exit 1.

#### Scenario: Old host tags are deleted first
- **WHEN** the user runs `stead build web`
- **THEN** stead runs `podman rmi --ignore registry.example.com/stead/web:web1 registry.example.com/stead/web:web1-test` before the first `podman build`

#### Scenario: Failed pin still deletes the host tags
- **WHEN** the user runs `stead build web` and skopeo fails for an app image of `web`
- **THEN** stead runs `podman rmi --ignore registry.example.com/stead/web:web1 registry.example.com/stead/web:web1-test`, runs no `podman build` and exits 1

#### Scenario: One host fails
- **WHEN** the user runs `stead build web` and the build of host `web1` fails
- **THEN** stead prints a line that starts `stead: host web1:` to stderr, builds `registry.example.com/stead/web:web1-test` and exits 1
