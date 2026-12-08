# app-format Specification

## Purpose
An app file, apps/<name>.yml in a layer or an image, defines one container or one pod of containers that the image runs as Podman Quadlets.

## Requirements
### Requirement: Single container keys
A single-container app SHALL use only the keys `image` (required), `port`, `host_port`, `publish` (list of Podman PublishPort values), `volumes`, `env`, `memory` (required), `cpus`, `health`, `rollback`, `autostart`, `host_root`, `network`, `secrets` and `quadlet`. Any other key SHALL fail.

#### Scenario: App without memory
- **WHEN** `images/web/apps/y.yml` has no `memory` key
- **THEN** stead prints `images/web/apps/y.yml:1: memory: required` and exits 1

#### Scenario: Unknown app key
- **WHEN** line 2 of `images/web/apps/y.yml` is `caddy: {domain: files.example.com}`
- **THEN** stead prints `images/web/apps/y.yml:2: caddy: unknown key` and exits 1

### Requirement: Port with host_port
An app that sets `host_port` SHALL set `port`, the container port that `host_port` publishes. A pod that sets `port` at its top level SHALL set `host_port`.

#### Scenario: Single app with host_port and no port
- **WHEN** `images/web/apps/y.yml` sets `host_port: 9000` on line 2 and has no `port`
- **THEN** stead prints `images/web/apps/y.yml:2: port: required, because host_port is set` and exits 1

#### Scenario: Pod with host_port and no port
- **WHEN** the pod app `images/db/apps/forum.yml` sets `host_port: 8080` on line 1 and has no top-level `port`
- **THEN** stead prints `images/db/apps/forum.yml:1: port: required, because host_port is set` and exits 1

#### Scenario: Pod with port and no host_port
- **WHEN** the pod app `images/db/apps/forum.yml` sets `port: 3000` on line 1 and has no `host_port`
- **THEN** stead prints `images/db/apps/forum.yml:1: host_port: required, because the pod sets port` and exits 1

### Requirement: Volume forms
Each `volumes` entry SHALL take one of three forms: `data[/sub]:path[:ro]` (the app's data folder), `config[/file]:path` (the app's `apps/<name>/` folder) or `/host/path:path[:ro]`. The container path SHALL be absolute. A `data` or `config` source SHALL fail when its sub-path holds a `..` segment, because it would leave the app's folder.

#### Scenario: Volume with an unknown source
- **WHEN** an `images/web/apps/site.yml` `volumes` entry on line 6 is `cache:/cache`
- **THEN** stead prints `images/web/apps/site.yml:6: volumes: bad volume cache:/cache, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]` and exits 1

#### Scenario: Data volume that leaves its folder
- **WHEN** an `images/web/apps/site.yml` `volumes` entry on line 6 is `data/../../etc:/etc`
- **THEN** stead prints `images/web/apps/site.yml:6: volumes: data/../../etc:/etc leaves the app's folder` and exits 1

### Requirement: Health is a full URL
`health` SHALL be a full http or https URL.

#### Scenario: Health without a scheme
- **WHEN** line 12 of `images/web/apps/site.yml` is `health: 127.0.0.1:8080/health`
- **THEN** stead prints `images/web/apps/site.yml:12: health: not a full URL: 127.0.0.1:8080/health` and exits 1

### Requirement: Network is own
An app's `network` SHALL be `own` when set.

#### Scenario: App network other than own
- **WHEN** line 16 of `images/web/apps/site.yml` is `network: host`
- **THEN** stead prints `images/web/apps/site.yml:16: network: must be own, not host` and exits 1

### Requirement: Raw quadlet lines
`quadlet` SHALL be a map from `Unit`, `Container` or `Service` to a list of raw `Key=value` lines. A line whose key is `Image`, `UserNS` or `Volume` SHALL fail, with or without spaces around the key and the `=`, because stead sets those itself.

#### Scenario: Raw Volume= line
- **WHEN** a `quadlet` `Container` line in `images/web/apps/site.yml` on line 21 is `Volume=/srv:/srv`
- **THEN** stead prints `images/web/apps/site.yml:21: quadlet: Volume= is set by stead` and exits 1

### Requirement: Pod keys
An app with `containers:` SHALL be a pod. Its top level SHALL hold only `containers`, `host_port`, `port` (the container port `host_port` publishes), `publish`, `network`, `rollback` and `autostart`, because Podman publishes ports and joins networks on the pod. A member key (`image`, `health`, `memory`, `cpus`, `volumes`, `env`, `secrets` or `quadlet`) at the top level SHALL fail. `containers` SHALL hold at least one member.

#### Scenario: Pod with every key
- **WHEN** pod app `forum` sets every pod-level key, `port: 3000` among them, and its members set every member key
- **THEN** `stead check` exits 0

#### Scenario: Member key at pod level
- **WHEN** line 2 of the pod app `images/db/apps/forum.yml` is `memory: 1G`
- **THEN** stead prints `images/db/apps/forum.yml:2: memory: set on each member, not on the pod` and exits 1

#### Scenario: Pod with no members
- **WHEN** line 3 of the pod app `images/db/apps/forum.yml` is `containers: []`
- **THEN** stead prints `images/db/apps/forum.yml:3: containers: a pod needs at least one member` and exits 1

### Requirement: Pod members
Each member SHALL hold only `image` (required), `port` (for a member nothing fronts), `health`, `memory` (required), `cpus`, `volumes`, `env`, `secrets` and `quadlet`. Members MAY name the same secret file. A pod-level key on a member (`host_port`, `publish`, `network`, `rollback` or `autostart`) SHALL fail.

#### Scenario: Member sets host_port
- **WHEN** a member of the pod app `images/db/apps/forum.yml` sets `host_port: 8081` on line 9
- **THEN** stead prints `images/db/apps/forum.yml:9: host_port: set on the pod, not on a member` and exits 1

#### Scenario: Pod member without memory
- **WHEN** the member that starts on line 17 of `images/db/apps/forum.yml` has no `memory`
- **THEN** stead prints `images/db/apps/forum.yml:17: memory: required` and exits 1

### Requirement: No host root in a pod
`host_root` SHALL fail on a pod and on a member, because a pod runs in its own user namespace.

#### Scenario: host_root on a pod
- **WHEN** line 2 of the pod app `images/db/apps/forum.yml` is `host_root: true`
- **THEN** stead prints `images/db/apps/forum.yml:2: host_root: not allowed in a pod` and exits 1
