# image-content Specification

## Purpose
An image carries files that stead generates from its apps, and the `rootfs/` files of its layers, of the image and of each host. This spec states which files those are, what they hold, and which clashes `stead check` reports. The files and boot check units of the plugins that ship are part of it, as the plugins spec states. stead's own services are not part of it.

## Requirements
### Requirement: Quadlet units per app
A single-container app `<app>` SHALL become `/usr/share/containers/systemd/<app>.container` with `ContainerName=<app>`. Every container unit SHALL hold `Pull=never`, `GlobalArgs=--storage-opt=additionalimagestore=/usr/lib/bootc/storage`, `NoNewPrivileges=true` and `HealthCmd=none`, and in its service `RestartSec=10`, `LockPersonality=true`, `RestrictRealtime=true` and `RestrictSUIDSGID=true`. The raw `quadlet` lines SHALL come last in their section.

#### Scenario: Single app becomes a container unit
- **WHEN** image `web` holds app `site` with the raw `Container` line `AddCapability=CHOWN`
- **THEN** `site.container` holds `ContainerName=site` and `Pull=never`, and `AddCapability=CHOWN` is the last line of `[Container]`

### Requirement: Dropped capabilities
Every container unit SHALL hold `DropCapability=ALL`, except that of a container whose `cap_add` holds `ALL`, because Podman refuses to add and drop all together. The other members of its pod SHALL keep the line.

#### Scenario: App with every capability
- **WHEN** app `site` sets `cap_add: [ALL]`
- **THEN** `site.container` holds `AddCapability=ALL` and no `DropCapability=ALL`

### Requirement: App keys in the unit
A container unit SHALL hold `Memory=` from `memory`, `PodmanArgs=--cpus=` from `cpus`, and for each bare `secrets` name `x` the line `EnvironmentFile=/run/stead/secrets/x.env`. Any `secrets` entry SHALL add `Requires=stead-secrets.service` and `After=stead-secrets.service`. A key that the app does not set SHALL add no line.

#### Scenario: App with neither host_port nor secrets
- **WHEN** app `y` sets only `image` and `memory: 64M`
- **THEN** `y.container` holds `Memory=64M`, and no `[Unit]` section, `PublishPort=` line or `PodmanArgs=--cpus=` line

### Requirement: Command, user, capabilities and tmpfs in the unit
`command` SHALL become `Exec=` and `user` SHALL become `User=`. Each `cap_add` entry SHALL become an `AddCapability=` line and each `tmpfs` entry a `Tmpfs=` line, in list order. `Exec=` and `Tmpfs=` SHALL hold each `$` and `%` twice, because systemd expands a single one. These lines SHALL come before the raw `Container` lines.

#### Scenario: App with command, user, cap_add and tmpfs
- **WHEN** app `site` sets `command: sh -c "echo $HOME ${X} %F" 'a  b'`, `user: 1000:1000`, `cap_add: [NET_BIND_SERVICE, CAP_KILL]` and `tmpfs: [/run, "/run/$app:size=50%,mode=1777"]`, and has the raw `Container` line `AddCapability=CHOWN`
- **THEN** `[Container]` of `site.container` ends with the lines `Exec=sh -c "echo $$HOME $${X} %%F" 'a  b'`, `User=1000:1000`, `AddCapability=NET_BIND_SERVICE`, `AddCapability=CAP_KILL`, `Tmpfs=/run`, `Tmpfs=/run/$$app:size=50%%,mode=1777` and `AddCapability=CHOWN`

### Requirement: Secret file entries in the unit
For each file entry `x/KEY:/path` in `secrets`, a container unit SHALL hold `Secret=stead-x_KEY,type=mount,target=/path` and no `EnvironmentFile=` line for that entry. These lines SHALL come in list order, after stead's own `EnvironmentFile=` lines and before the raw quadlet lines.

#### Scenario: App with a secret file entry
- **WHEN** app `site` lists `secrets: [site/KEY:/run/secrets/key, site]`
- **THEN** `site.container` holds `EnvironmentFile=/run/stead/secrets/site.env` and then `Secret=stead-site_KEY,type=mount,target=/run/secrets/key`, and no other secrets line

### Requirement: Env file
The `env` keys of a container SHALL go to the file `/usr/share/stead/env/<container>.env`, one `KEY=value` line per key with the value byte for byte. The unit SHALL name that file in an `EnvironmentFile=` line and hold no `Environment=` line, because Podman reads an env file without any quoting or expansion.

#### Scenario: Environment value with special characters
- **WHEN** app `y` sets the `env` key `V` to `"q" ${X} $ 50% \ b `, which ends in a space
- **THEN** `/usr/share/stead/env/y.env` holds exactly `V=`, that value and a line break, and `y.container` holds `EnvironmentFile=/usr/share/stead/env/y.env` and no `Environment=` line

### Requirement: User namespace and ports
A single-container app SHALL run with `UserNS=auto`, or `UserNS=host` with `host_root: true`. It SHALL publish `host_port` as `PublishPort=127.0.0.1:<host_port>:<port>`, unless it has `network: host`, and each `publish` value as its own `PublishPort=` line.

#### Scenario: App with host_root
- **WHEN** app `y` sets `host_root: true`
- **THEN** `y.container` holds `UserNS=host`

### Requirement: Autostart in the unit
With autostart a container unit and a pod unit SHALL hold `Restart=always`, and a single-container app or a pod SHALL hold `WantedBy=multi-user.target`. Without it the unit SHALL hold `Restart=on-failure` and no `[Install]` section.

#### Scenario: App with autostart: false
- **WHEN** app `y` sets `autostart: false`
- **THEN** `y.container` holds `Restart=on-failure` and no `[Install]` section

#### Scenario: Pod app without autostart
- **WHEN** pod app `forum` sets `autostart: false`
- **THEN** `forum.pod` holds `Restart=on-failure` and no `[Install]` section

### Requirement: Pod units
A pod app `<app>` SHALL become `<app>.pod` with `PodName=<app>`, and one `<app>-<name>.container` per member with `ContainerName=<app>-<name>` and `Pod=<app>.pod`. The pod unit SHALL hold the `Network=` and `PublishPort=` lines, the `[Install]` section, and in its service the lines every container unit's service holds, because each member stops with the pod's service. A member unit SHALL hold no `Network=`, `PublishPort=` or `UserNS=` line and no `[Install]` section.

#### Scenario: Pod app becomes a pod unit and member units
- **WHEN** image `db` holds pod app `forum` with `host_port: 8080`, `port: 3000`, `network: own` and members `app` and `db`
- **THEN** `forum.pod` holds `Network=forum.network`, `PublishPort=127.0.0.1:8080:3000` and in its service `LockPersonality=true`, `RestrictRealtime=true` and `RestrictSUIDSGID=true`, and `forum-app.container` holds `ContainerName=forum-app` and `Pod=forum.pod`

### Requirement: User IDs of a pod
A pod unit SHALL hold `UserNS=auto:size=65536`, because Podman gives a pod 1024 user IDs without a size, and a member that runs as a higher user, such as `nobody` with 65534, does not start.

#### Scenario: Pod gets 65536 user IDs
- **WHEN** image `db` holds pod app `forum` and image `web` holds single-container app `y`
- **THEN** `forum.pod` holds `UserNS=auto:size=65536`, and `y.container` holds `UserNS=auto`

### Requirement: Unit names
Two units of one image SHALL NOT take the same systemd service name or Podman container name. A container takes its `ContainerName`, a pod takes `<app>-pod` and, for its infra container, `<app>-infra`, and a network takes `<name>-network`. `stead check` SHALL report a clash at the image's folder, naming both units.

#### Scenario: Pod member with the name of another app
- **WHEN** image `db` holds pod app `forum` with member `db` and a single-container app `forum-db`
- **THEN** stead prints `images/db: pod forum's member db and app forum-db both take the name forum-db` and exits 1

#### Scenario: Pod member named infra
- **WHEN** a member of pod app `forum` in image `db` has `name: infra`
- **THEN** stead prints `images/db: pod forum's infra container and pod forum's member infra both take the name forum-infra` and exits 1

### Requirement: Volume sources
A `data[/sub]:path[:ro]` volume SHALL mount `<data_root>/<app>[/sub]` with the option `idmap`, or `ro,idmap`. `data_root` SHALL default to `/var/lib/stead`. A `config[/file]:path` volume SHALL mount `/usr/share/stead/apps/<app>[/file]` read-only, and the image SHALL hold the app's `apps/<app>/` folder at `/usr/share/stead/apps/<app>/`, where no app name can meet another generated path. A host path volume SHALL be passed on as written.

#### Scenario: Data, config and host path volumes
- **WHEN** app `site` of image `web`, whose `data_root` is `/var/lib/appdata`, has the volumes `data/uploads:/uploads`, `data:/all:ro`, `config/conf.txt:/etc/site/conf.txt` and `/srv/media:/media:ro`
- **THEN** `site.container` holds `Volume=/var/lib/appdata/site/uploads:/uploads:idmap`, `Volume=/var/lib/appdata/site:/all:ro,idmap`, `Volume=/usr/share/stead/apps/site/conf.txt:/etc/site/conf.txt:ro` and `Volume=/srv/media:/media:ro`, and the image holds `/usr/share/stead/apps/site/conf.txt`

### Requirement: Network
Every image SHALL hold `stead.network` with `NetworkName=stead`, `InterfaceName=stead0` and `NetworkDeleteOnStop=true`, and `Subnet=` when `image.yml` sets `subnet`. Every network unit SHALL hold `NetworkDeleteOnStop=true`, so that a changed unit reaches a host on its next boot: Podman keeps a network that exists as it is. An app with no `network` key SHALL join it with `Network=stead.network`. On a pod the `Network=` line SHALL be on the pod unit only.

#### Scenario: App on the shared network
- **WHEN** image `web` sets `subnet: 10.89.0.0/24` and its app `y` has no `network` key
- **THEN** `stead.network` holds `InterfaceName=stead0`, `NetworkDeleteOnStop=true` and `Subnet=10.89.0.0/24` and no `[Unit]` section, and `y.container` holds `Network=stead.network`

### Requirement: Own network
An app with `network: own` SHALL get `<app>.network` and join that instead. The unit SHALL hold `NetworkName=<app>`, `Options=isolate=strict` and `InterfaceName=st-<app>`, and in `[Unit]` `Wants=stead-network.service` and `After=stead-network.service`, so that the shared network always takes its subnet first.

#### Scenario: App on its own network
- **WHEN** app `site` sets `network: own`
- **THEN** the image holds `site.network` with `NetworkName=site`, `Options=isolate=strict`, `InterfaceName=st-site` and `NetworkDeleteOnStop=true`, its `[Unit]` holds `Wants=stead-network.service` and `After=stead-network.service`, and `site.container` holds `Network=site.network`

### Requirement: Host network
An app with `network: host` SHALL hold `Network=host`, get no network unit and publish no port.

#### Scenario: App on the host network
- **WHEN** app `tunnel` of image `web` sets `network: host`
- **THEN** `tunnel.container` holds `Network=host` and not `Network=stead.network`, and the image holds no `tunnel.network`

#### Scenario: Pod on the host network
- **WHEN** pod app `forum` sets `network: host`
- **THEN** `forum.pod` holds `Network=host`, and no member unit holds a `Network=` line

### Requirement: Bound images
For every container unit the image SHALL hold a symlink `/usr/lib/bootc/bound-images.d/<unit>.container` to the unit file, so that bootc ships the app's image with the host image. A pod unit SHALL get no link.

#### Scenario: Bound image link per container
- **WHEN** image `db` holds pod app `forum` with members `app` and `db`
- **THEN** `/usr/lib/bootc/bound-images.d/` holds only `forum-app.container` and `forum-db.container`, and the first points to `/usr/share/containers/systemd/forum-app.container`

### Requirement: Data folders
`/usr/lib/tmpfiles.d/stead-apps.conf` SHALL create, as `d <dir> 0755 root root -`, each app's data folder and each data sub-folder that a volume names.

#### Scenario: Data folders of image web
- **WHEN** image `web` has `data_root: /var/lib/appdata` and apps `site`, with the volume `data/uploads:/uploads`, `tunnel`, `x` and `y`
- **THEN** the file holds one line each for `/var/lib/appdata/site`, `/var/lib/appdata/site/uploads`, `/var/lib/appdata/tunnel`, `/var/lib/appdata/x` and `/var/lib/appdata/y`

### Requirement: Boot check
A unit of an app or a plugin SHALL fail its boot check when it is not active after 60 s, or when its `NRestarts` changed in those 60 s. The required script SHALL print the failures to stderr. Then it SHALL exit 1, unless `/usr/libexec/stead/settled` exits 0: in that case it SHALL run `/usr/libexec/stead/alert warning <title>` once with them on stdin, and exit 0 whatever that returns. The wanted script SHALL run `/usr/libexec/stead/alert warning <title>` with the failures on stdin.

#### Scenario: Boot check passes when every unit is active and healthy
- **WHEN** every unit of pod app `forum` is active with `NRestarts` unchanged and `http://127.0.0.1:8080/health` answers 200
- **THEN** the required script exits 0 after 60 s

#### Scenario: Required boot check fails on a restarted unit
- **WHEN** `NRestarts` of `forum-db.service` grows during the 60 s while an update is being tried
- **THEN** the required script names `forum-db.service` on stderr and exits 1

#### Scenario: Failed app without an update alerts and passes
- **WHEN** `forum-db.service` of host `db1.example.com` is not active after a normal reboot
- **THEN** the required script names `forum-db.service` on stderr, runs `/usr/libexec/stead/alert` once with `warning` and `db1.example.com: apps failed their boot check, and there is no update to undo`, and exits 0

### Requirement: Boot check deadline
A `health` URL SHALL fail its boot check when it gives no 2xx answer within 180 s of the script's start. The script SHALL measure those 180 s on the clock, so the time that a request takes counts, and SHALL poll each URL in its own shell. It SHALL NOT verify the certificate of an https URL, because a local health URL checks that the app answers, not its certificate.

#### Scenario: Required boot check fails on an unhealthy URL
- **WHEN** `http://127.0.0.1:8080/health` answers 503 every time, 5 s after each request, while an update is being tried
- **THEN** the required script names the URL on stderr and exits 1 between 175 s and 180 s after its start

#### Scenario: Health URL with a certificate that curl does not trust
- **WHEN** app `site` sets `health: https://127.0.0.1:8080/health`, which answers 200 with a certificate that curl rejects unless it gets `-k`
- **THEN** the wanted script exits 0

#### Scenario: Wanted boot check calls the alert runner
- **WHEN** app `site` has `rollback: false` and `site.service` is not active
- **THEN** the wanted script runs `/usr/libexec/stead/alert warning` with a title, and `site.service` is on its stdin

### Requirement: Boot check files
The image SHALL hold `/usr/lib/greenboot/check/required.d/50-stead-apps.sh` for its autostart apps and plugin check units with rollback, and `/usr/lib/greenboot/check/wanted.d/50-stead-apps.sh` for those with `rollback: false`. Each script SHALL exist only when it has an app or a plugin check unit to check.

#### Scenario: No wanted check when every app rolls back
- **WHEN** image `db` holds only pod app `forum`, with `rollback: true`
- **THEN** the image holds the required script and the drop-in, and no wanted script

### Requirement: Boot check order
When any app has autostart or a plugin that ships has check units, the image SHALL hold a drop-in that orders `greenboot-healthcheck.service` after the units of every autostart app, in the order of the app list, and then the check units of each plugin, whatever their `rollback`. The units of an app with `autostart: false` SHALL NOT be in it.

#### Scenario: Boot check waits for the units
- **WHEN** image `db` holds pod app `forum` with members `app` and `db` and `rollback: false`
- **THEN** `/usr/lib/systemd/system/greenboot-healthcheck.service.d/50-stead-apps.conf` holds exactly `[Unit]` and `After=forum-pod.service forum-app.service forum-db.service`

#### Scenario: Boot check waits for every autostart app in list order
- **WHEN** image `web` holds the autostart apps `site`, with `rollback: false`, `tunnel`, `x` and `y`
- **THEN** the drop-in holds `After=site.service tunnel.service x.service y.service`

#### Scenario: Boot check does not wait for an app without autostart
- **WHEN** app `y` of image `web` sets `autostart: false`
- **THEN** the drop-in holds `After=site.service tunnel.service x.service`

### Requirement: Layer files
The image SHALL hold the `rootfs/` files of each layer it imports and then its own, at the same paths. An image file SHALL replace a layer file. Two imported layers SHALL NOT hold the same path: `stead check` SHALL report it at the second layer's file, naming the image and both layers. A symlink SHALL stay a symlink with its target unchanged. A file SHALL get mode 755 when it is executable in the repo and 644 otherwise. Every folder that stead writes SHALL get mode 755, whatever the umask.

#### Scenario: Image file replaces a layer file
- **WHEN** layer `base` holds `rootfs/etc/motd` and image `web`, which imports it, holds its own `rootfs/etc/motd`
- **THEN** `/etc/motd` in the image is the image's file

#### Scenario: Two layers hold the same file
- **WHEN** image `web` imports layers `base` and `extra`, which both hold `rootfs/etc/motd`
- **THEN** stead prints `layers/extra/rootfs/etc/motd: image web: layers base and extra both hold this file` and exits 1

#### Scenario: Symlink in rootfs
- **WHEN** `layers/base/rootfs/etc/localtime` is a symlink to `../usr/share/zoneinfo/UTC`, which the repo does not hold
- **THEN** `/etc/localtime` in the image is a symlink to `../usr/share/zoneinfo/UTC`

#### Scenario: Folders get mode 755
- **WHEN** stead writes the tree of image `web` under the umask 077
- **THEN** every folder it made has mode 755

### Requirement: Host files
A host SHALL add to its image `/etc/hostname` with its `hostname`, each `secrets/*.env.sops` file at `/usr/share/stead/secrets/`, and its `rootfs/` files, which replace the image's files at the same paths.

#### Scenario: Host gets its hostname and secrets
- **WHEN** host `web1` has `hostname: web1.example.com`, `secrets/site.env.sops` and `secrets/app.env.sops`, and no `rootfs/`
- **THEN** it adds `/etc/hostname` holding `web1.example.com`, `/usr/share/stead/secrets/site.env.sops` and `/usr/share/stead/secrets/app.env.sops`, and nothing else

#### Scenario: Host rootfs replaces the hostname
- **WHEN** host `web1` holds `rootfs/etc/hostname` with `other.example.com`
- **THEN** `/etc/hostname` on the host holds `other.example.com`

#### Scenario: App named secrets beside a host's secrets
- **WHEN** image `web` holds an app `secrets` whose folder holds `site.env.sops`, and host `web1` of that image holds `secrets/site.env.sops`
- **THEN** the image holds `/usr/share/stead/apps/secrets/site.env.sops`, the host adds `/usr/share/stead/secrets/site.env.sops`, and nothing fails

### Requirement: Generated files are not replaced
A `rootfs/` file of a layer, an image or a host SHALL NOT sit at a path under `/usr` that stead generates for that image or host, or at the path of one of stead's host files in that image, such as `/usr/libexec/stead/update` or `/usr/lib/stead/registry`. `/usr/lib/systemd/system/stead-update.timer` is such a path in every image, also when `image.yml` sets no `update`. `stead check` SHALL report it at the file. A generated path under `/etc` MAY be replaced.

#### Scenario: rootfs file at a generated path
- **WHEN** layer `base`, which image `web` imports, holds `rootfs/usr/lib/tmpfiles.d/stead-apps.conf`
- **THEN** stead prints `layers/base/rootfs/usr/lib/tmpfiles.d/stead-apps.conf: stead generates this file for image web` and exits 1

#### Scenario: rootfs file at the path of a host file
- **WHEN** layer `base`, which image `web` imports, holds `rootfs/usr/libexec/stead/update`, and host `db1` holds `rootfs/usr/lib/stead/registry`
- **THEN** stead prints `hosts/db1/rootfs/usr/lib/stead/registry: stead generates this file for host db1` and `layers/base/rootfs/usr/libexec/stead/update: stead generates this file for image web`, and exits 1

#### Scenario: rootfs timer in an image without an update time
- **WHEN** `images/db/image.yml` sets no `update`, and image `db` holds `rootfs/usr/lib/systemd/system/stead-update.timer`
- **THEN** stead prints `images/db/rootfs/usr/lib/systemd/system/stead-update.timer: stead generates this file for image db` and exits 1

### Requirement: NetworkManager keyfiles
A `rootfs/` file under `etc/NetworkManager/system-connections/` SHALL get mode 600, because NetworkManager ignores a keyfile that others can read.

#### Scenario: Keyfile gets mode 600
- **WHEN** layer `base` holds `rootfs/etc/NetworkManager/system-connections/lan.nmconnection` with mode 644
- **THEN** the file has mode 600 in the image

### Requirement: Pinned images
Every `Image=` line SHALL name the app's image as `<registry>/<path>@sha256:<digest>`, with no tag. The first part of an `image` value SHALL count as a registry only when it holds `.` or `:` or is `localhost`; otherwise the registry SHALL be `docker.io`, and a one-part name SHALL go under `library/`. An `image` value that holds a digest SHALL keep it.

#### Scenario: Image reference without a registry
- **WHEN** app `y` sets `image: postgres:16`
- **THEN** `y.container` holds `Image=docker.io/library/postgres@sha256:` followed by the digest of `docker.io/library/postgres:16`

#### Scenario: Reference that already holds a digest
- **WHEN** app `y` sets `image: registry.example.com/y:1@sha256:2222222222222222222222222222222222222222222222222222222222222222`
- **THEN** `y.container` holds `Image=registry.example.com/y@sha256:2222222222222222222222222222222222222222222222222222222222222222`
