# host-files Specification

## Purpose
Every stead image carries the same host files: a scheduled updater that never applies an image the host rolled back from, a record of each image that failed its health checks as an update, alert scripts, a unit that decrypts the host's secrets with the host's SSH key, the registry login, the subordinate IDs that apps run in and a boot-time relabel of the host's SSH key. stead writes them into the build context of each image and switches them on by the image's and the host's data. On a host whose `/boot` is on btrfs, a boot that fails its health checks counts the GRUB boot counter down, so a bad image whose boots fail their health checks rolls back. On every host, stead removes the counter that greenboot leaves behind when it gives up, so the host can be rebooted and updated like any other.

## Requirements
### Requirement: Updater
`stead-update.service` SHALL download the newest version of the host's image without queueing it for the next boot, and SHALL then apply exactly the version it downloaded and reboot into it. With no newer version it SHALL change nothing, run no `rpm-ostree cleanup`, and exit 0.
#### Scenario: Newer image is applied
- **WHEN** the registry holds a newer image with digest `sha256:3406f0f1…` and `/var/lib/stead/bad-digests` does not list that digest
- **THEN** the updater runs `bootc upgrade --download-only` and then `bootc upgrade --from-downloaded --apply`

### Requirement: Never-again list
The updater SHALL NOT apply a downloaded image whose digest is a line of `/var/lib/stead/bad-digests`. It SHALL log the skip, discard the downloaded image with `rpm-ostree cleanup -p` and exit 0, and the host keeps booting its current image. A digest that the list holds more than once is skipped the same way.

#### Scenario: Rolled-back image is skipped
- **WHEN** the host failed its health checks on `sha256:3406f0f1…`, rolled back, and the updater downloads `sha256:3406f0f1…` again
- **THEN** the updater does not apply it, runs `rpm-ostree cleanup -p` once and exits 0

### Requirement: Red-boot record
When a boot fails its health checks while an update is being tried, or while stead cannot tell, the host SHALL add the digest of the booted image to `/var/lib/stead/bad-digests` as one line. When `/usr/libexec/stead/settled` exits 0, it SHALL add nothing. It SHALL keep every line already there.

#### Scenario: Red boot is recorded
- **WHEN** `/var/lib/stead/bad-digests` already lists `sha256:eabb646d…` and the first boot of the update `sha256:6db06b24…` fails its health checks
- **THEN** the file holds exactly `sha256:eabb646d…` and then `sha256:6db06b24…`, each on one line

#### Scenario: Red boot without an update is not recorded
- **WHEN** `/var/lib/stead/bad-digests` lists `sha256:eabb646d…` and a normal reboot of `sha256:6db06b24…` fails its health checks
- **THEN** the file still holds exactly `sha256:eabb646d…`

### Requirement: Settled boot
`/usr/libexec/stead/settled` SHALL exit 0 only when the boot is surely not trying an update: when `grub2-editenv /boot/grub2/grubenv list` shows no variable that starts with `greenboot_`, or only `greenboot_next_deployment_id` with another digest than the booted image's. In every other case, such as a command that fails, it SHALL exit with another code.

#### Scenario: Boot without an update is settled
- **WHEN** the list shows `boot_success=1` and no variable that starts with `greenboot_`
- **THEN** `/usr/libexec/stead/settled` exits 0

#### Scenario: Boot of an update is not settled
- **WHEN** the host booted `sha256:6db06b24…` and the list shows `greenboot_next_deployment_id=sha256:6db06b24…`
- **THEN** `/usr/libexec/stead/settled` does not exit 0

#### Scenario: Unknown greenboot variable is not settled
- **WHEN** the list shows `greenboot_some_future_name=1`
- **THEN** `/usr/libexec/stead/settled` does not exit 0

### Requirement: Boot counter on btrfs
When `/boot` is on btrfs and `boot_counter` is above 0, a boot that fails its health checks SHALL lower it by one before greenboot reads it, also when `/boot` is mounted read-only. When `/boot` cannot be made writable, stead SHALL write nothing and log the reason. On any other file system, stead SHALL NOT change `boot_counter`, except to remove it after greenboot has given up.

#### Scenario: Red boot on a btrfs /boot counts down
- **WHEN** `/boot` is on btrfs and mounted read-only, `grub2-editenv /boot/grub2/grubenv list` shows `boot_counter=3`, and a boot fails its health checks
- **THEN** `grub2-editenv /boot/grub2/grubenv list` shows `boot_counter=2`

### Requirement: Left-over boot counter
When a boot fails its health checks and `boot_counter` is 0 or below, stead SHALL remove `boot_counter`, also when `/boot` is mounted read-only, so the host stays up and its next reboot starts the same image with four new tries. stead SHALL leave the counter alone while it is above 0, and while `greenboot_next_deployment_id` is set, because then the second boot entry is the way back from a failed rollback. After health checks that passed, stead SHALL NOT read or change it.

#### Scenario: Counter is removed after greenboot gave up
- **WHEN** a boot fails its health checks and `grub2-editenv /boot/grub2/grubenv list` shows `boot_counter=0` and no `greenboot_next_deployment_id`
- **THEN** `grub2-editenv /boot/grub2/grubenv list` shows no `boot_counter`

#### Scenario: Counter stays after a failed rollback
- **WHEN** a boot fails its health checks and `grub2-editenv /boot/grub2/grubenv list` shows `boot_counter=0` and `greenboot_next_deployment_id=sha256:6429bcd6…`
- **THEN** `grub2-editenv /boot/grub2/grubenv list` still shows `boot_counter=0`

### Requirement: Alert scripts
`/usr/libexec/stead/alert <red|warning> <title>` SHALL run each executable in `/usr/lib/stead/alert.d` in name order with both arguments and the text from its own stdin. It SHALL stop a script after 40 seconds, go on when a script fails, and always exit 0. With no script it SHALL only log the alert. A boot that fails its health checks SHALL raise a `red` alert with the last 15 journal lines of `greenboot-healthcheck.service`.
#### Scenario: One alert script fails
- **WHEN** `/usr/lib/stead/alert.d` holds `10-bad`, which exits 1, and `20-good`, and a boot fails its health checks
- **THEN** `20-good` runs after `10-bad` with `red`, a title that starts with the host name and the 15 journal lines, and the alert exits 0

### Requirement: Updater failure alerts
When `stead-update.service` fails, `stead-alert@stead-update.service.service` SHALL raise a `warning` alert with the unit name as its title and the last 50 journal lines of the unit.

#### Scenario: Updater failure alerts
- **WHEN** `stead-update.service` fails, its journal holds 60 lines and `/usr/lib/stead/alert.d` holds `20-good`
- **THEN** `20-good` runs with `warning`, `stead-update.service` and lines 11 to 60 of the journal

### Requirement: Secrets unit
`stead-secrets.service` SHALL run at every boot. It SHALL decrypt each `/usr/share/stead/secrets/<name>.env.sops` with the host's SSH key, `/etc/ssh/ssh_host_ed25519_key`, to `/run/stead/secrets/<name>.env`, mode 0600, in a folder of mode 0700. It SHALL NOT wait for the key: without it the unit fails at once.

#### Scenario: App secrets are decrypted
- **WHEN** `/usr/share/stead/secrets/app.env.sops` holds `TOKEN=s3cret` encrypted for the public key of `/etc/ssh/ssh_host_ed25519_key`
- **THEN** `/run/stead/secrets/app.env` holds `TOKEN=s3cret` and has mode 0600

### Requirement: Podman secrets
After it decrypts and writes the registry login, the secrets unit SHALL remove each podman secret whose name starts with `stead-`. After it decrypts, for each file entry `<file>/<KEY>:<path>` that an app of the image lists, pod members included, it SHALL create the podman secret `stead-<file>_<KEY>`. The secret holds the text after the first `=` of KEY's line in `<file>.env`, byte for byte. A file or a KEY that is missing at boot SHALL fail the unit.

#### Scenario: Podman secrets follow the image
- **WHEN** the podman secret store holds `stead-old_K`, `stead-app_URL` with the value `stale`, and `other`, an app lists `app/URL:/run/secrets/url`, and `app.env` holds `URL=new`
- **THEN** the store holds exactly `other` and `stead-app_URL` with the value `new`

#### Scenario: Secret value byte for byte
- **WHEN** an app lists `app/URL:/run/secrets/url` and `app/URL_2:/run/secrets/url2`, and `app.env` holds `URL=https://z/api?api_key=a=b `, which ends in a space, and `URL_2=x`
- **THEN** `stead-app_URL` holds exactly `https://z/api?api_key=a=b `, with no line break

#### Scenario: KEY missing at boot
- **WHEN** an app lists `app/URL:/run/secrets/url` and `app.env` holds `TOKEN=x` and `URL_2=y`
- **THEN** the unit fails and creates no podman secret

#### Scenario: Podman fault keeps the registry login
- **WHEN** podman fails at boot and the host has `registry.env`
- **THEN** `/run/ostree/auth.json` is written and the unit fails

### Requirement: Registry login
When the secrets include `registry.env`, the secrets unit SHALL write `/run/ostree/auth.json`, mode 0600, with one login for the registry of the image's `address`: everything before the first `/`, port included. The login SHALL be `REGISTRY_USER` and `REGISTRY_TOKEN` from `registry.env`, read as text and never run as shell.

#### Scenario: Registry with a port
- **WHEN** the image's `address` is `registry.example.com:5000/stead/web` and `registry.env` holds `REGISTRY_USER=bot` and `REGISTRY_TOKEN=a b$(touch /tmp/pwned)`
- **THEN** `/run/ostree/auth.json` holds the login `bot:a b$(touch /tmp/pwned)` for `registry.example.com:5000`, and `/tmp/pwned` does not exist

### Requirement: Subordinate IDs
The image's `/etc/subuid` and `/etc/subgid` SHALL each hold the line `containers:2147483647:2147483648`, the range that gives each app with `UserNS=auto` its IDs. A host that edited its own file before it ran an image with this line keeps its file, so it does not get the line.

#### Scenario: Apps get subordinate IDs
- **WHEN** stead writes the host files of an image
- **THEN** `/etc/subuid` and `/etc/subgid` each hold the line `containers:2147483647:2147483648`

### Requirement: Host key label
At each boot the host SHALL relabel `/etc/ssh/ssh_host_ed25519_key` to its default SELinux label and set its mode to 0600 and its owner to root, so that sshd offers a key written into a new deployment before its first boot.

#### Scenario: Host key is relabelled at boot
- **WHEN** stead writes the host files of an image
- **THEN** `/usr/lib/tmpfiles.d/stead.conf` holds the line `z /etc/ssh/ssh_host_ed25519_key 0600 root root -`

### Requirement: Units follow the data
The image SHALL hold `stead-update.timer` only when its `image.yml` sets `update`, with that value as `OnCalendar` and `Persistent=true`. stead SHALL report each of its units as on or off, with the reason. stead SHALL always report `bootc-fetch-apply-updates.timer` as a unit to disable, with the reason `stead-update replaces it`. stead SHALL NOT write a drop-in for `stead-update.service`: a plugin that the updater waits for ships its own.

#### Scenario: Image without an update time
- **WHEN** `images/db/image.yml` has no `update`
- **THEN** the image holds no `stead-update.timer`, and stead reports `stead-update.timer` off with `no update time in image.yml` and `stead-secrets.service` on with `runs at every boot`

#### Scenario: Stock update timer is disabled
- **WHEN** stead writes the host files of an image, with or without `update` in its `image.yml`
- **THEN** stead reports exactly `bootc-fetch-apply-updates.timer` to disable, with `stead-update replaces it`

### Requirement: File modes
stead SHALL write each host file that starts with `#!` with mode 0755, each other host file with mode 0644 and each folder with mode 0755, whatever the umask of the build.

#### Scenario: Build under umask 077
- **WHEN** stead writes the host files under umask 077
- **THEN** `/usr/libexec/stead/update` has mode 0755 and `/usr/lib/systemd/system/stead-update.service` has mode 0644
