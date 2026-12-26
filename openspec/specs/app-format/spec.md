# app-format Specification

## Purpose
An app file, apps/<name>.yml in a layer or an image, defines one container or one pod of containers that the image runs as Podman Quadlets.

## Requirements
### Requirement: Single container keys
A single-container app SHALL use only the keys `image` (required), `port`, `host_port`, `publish` (list of `ip:host:container[/proto]` values), `volumes`, `env`, `memory` (required), `cpus`, `command`, `user`, `cap_add`, `tmpfs`, `health`, `rollback`, `autostart`, `host_root`, `network`, `secrets` and `quadlet`, and a key named after a plugin that takes app settings. Any other key SHALL fail.

#### Scenario: App without memory
- **WHEN** `images/web/apps/y.yml` has no `memory` key
- **THEN** stead prints `images/web/apps/y.yml:1: memory: required` and exits 1

#### Scenario: Unknown app key
- **WHEN** plugin `bell` has `app_settings: true`, line 2 of `images/web/apps/y.yml` is `bell: {sound: ding}`, and image `web` does not list `bell`
- **THEN** stead prints `images/web/apps/y.yml:2: bell: image web does not list plugin bell` and exits 1, and once `web` lists `bell` the key passes

#### Scenario: App key that no plugin defines
- **WHEN** line 2 of `images/web/apps/y.yml` is `colour: red`, and no plugin is named `colour`
- **THEN** stead prints `images/web/apps/y.yml:2: colour: unknown key` and exits 1

### Requirement: Port with host_port
An app that sets `host_port` SHALL set `port`, the container port that `host_port` publishes. A pod that sets `port` at its top level SHALL set `host_port`. Neither rule applies to an app with `network: host`.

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
`health` SHALL be a full http or https URL. It SHALL point at a port that the app publishes: the `host_port` on `127.0.0.1` or `localhost`, or the host port of a tcp `publish` value whose address is the URL's host, `0.0.0.0` or `[::]`. A pod member's URL SHALL point at a port that its pod publishes. An app with `network: host` is exempt.

#### Scenario: Health without a scheme
- **WHEN** line 12 of `images/web/apps/site.yml` is `health: 127.0.0.1:8080/health`
- **THEN** stead prints `images/web/apps/site.yml:12: health: not a full URL: 127.0.0.1:8080/health` and exits 1

#### Scenario: Health URL on an address the app does not publish
- **WHEN** line 12 of `images/web/apps/site.yml` is `health: http://192.0.2.1:8080/health` and the app publishes port 8080 only as its `host_port`
- **THEN** stead prints `images/web/apps/site.yml:12: health: the app does not publish 192.0.2.1:8080` and exits 1

### Requirement: Network values
An app's `network` SHALL be `own` or `host` when set. An app with `network: host` SHALL NOT set `port` or `publish`, because it uses the host's ports directly. Its `host_port` is the port that the app listens on, on the host. An app with `network: own` SHALL have a name of at most 12 characters, because the name of its network interface is `st-<app>` and Linux allows 15 characters.

#### Scenario: App network other than own or host
- **WHEN** line 16 of `images/web/apps/site.yml` is `network: bridge`
- **THEN** stead prints `images/web/apps/site.yml:16: network: must be own or host, not bridge` and exits 1

#### Scenario: Host network with host_port
- **WHEN** `images/web/apps/y.yml` sets `network: host` and `host_port: 9000`, and no `port`
- **THEN** `stead check` exits 0

#### Scenario: Host network with port
- **WHEN** `images/web/apps/y.yml` sets `network: host` and, on line 2, `port: 80`
- **THEN** stead prints `images/web/apps/y.yml:2: port: not allowed with network: host` and exits 1

#### Scenario: Host network with publish
- **WHEN** `images/web/apps/cache.yml` sets `network: host` and, on line 4, `publish`
- **THEN** stead prints `images/web/apps/cache.yml:4: publish: not allowed with network: host` and exits 1

#### Scenario: Own network with a name of 13 characters
- **WHEN** `images/web/apps/abcdefghijklm.yml` sets `network: own` on line 3
- **THEN** stead prints `images/web/apps/abcdefghijklm.yml:3: network: own needs an app name of at most 12 characters, for the name of its network interface` and exits 1, but the name `abcdefghijkl`, of 12 characters, passes

### Requirement: Secret entries
Each `secrets` entry SHALL be a bare name `<file>` or a file entry `<file>/<KEY>:<path>`, which mounts the value of `<KEY>` in the host's secret file `<file>` at `<path>` in the container. A file entry SHALL fail at its line when it has no `:` or an empty file or KEY, when KEY does not match `[A-Za-z_][A-Za-z0-9_]*`, when the path does not match `(/[A-Za-z0-9._-]+)+` or holds a `.` or `..` segment, and when `stead-<file>_<KEY>` is over 253 characters.

#### Scenario: Secret entry with a bad KEY
- **WHEN** an `images/web/apps/site.yml` `secrets` entry on line 17 is `site/1KEY:/run/secrets/k`
- **THEN** stead prints `images/web/apps/site.yml:17: secrets: site/1KEY:/run/secrets/k: bad KEY 1KEY, want letters, digits and _, not starting with a digit` and exits 1

### Requirement: Secret targets
A file entry SHALL fail at its line when a volume or an earlier file entry of the same container has the same target path.

#### Scenario: Secret target shared with a volume
- **WHEN** an `images/web/apps/site.yml` `secrets` entry on line 17 is `site/KEY:/uploads` and a `volumes` entry is `data/uploads:/uploads`
- **THEN** stead prints `images/web/apps/site.yml:17: secrets: site/KEY:/uploads: /uploads is also the target of data/uploads:/uploads` and exits 1

### Requirement: Env values
An `env` value SHALL NOT hold a line break, because Podman reads the env file line by line. An `env` key SHALL NOT be empty, hold `=` or a line break, or start with `#`, a space or a tab, because Podman would read such a line as another key or as a comment. Any other key SHALL pass.

#### Scenario: Environment key that Podman misreads
- **WHEN** the `env` of `images/web/apps/y.yml` holds the keys `_OK1` and `discovery.type`, and on line 8 the key `A=B`, or a key that is empty, holds a line break, or starts with `#` or a space
- **THEN** stead prints `images/web/apps/y.yml:8: env: bad key "A=B": a key holds no = or line break, and does not start with # or a space`, the same for each other bad key at its line, nothing for `_OK1` and `discovery.type`, and exits 1

#### Scenario: Environment value with a line break
- **WHEN** the `env` key `B` on line 7 of `images/web/apps/y.yml` has a value of two lines
- **THEN** stead prints `images/web/apps/y.yml:7: env: B: the value holds a line break` and exits 1

### Requirement: Command
`command` SHALL be a string, the arguments that the container gets in place of its image's default command. Its words and quotes are read as in a raw `Exec=` line, but `$` and `%` SHALL reach the container as written. A value that is empty, holds a line break or ends in a backslash SHALL fail.

#### Scenario: Command with a line break
- **WHEN** line 3 of `images/web/apps/a.yml` is `command: "run\nnow"`
- **THEN** stead prints `images/web/apps/a.yml:3: command: want one line that is not empty and does not end in a backslash` and exits 1

### Requirement: Words of a command
An empty quoted word in `command` SHALL fail, because quadlet cuts the command off there, but empty quotes in a longer word, such as `a""b`, SHALL pass. A backslash before anything but `a`, `b`, `f`, `n`, `r`, `t`, `v`, `s`, `\`, `"` or `'` SHALL fail, because quadlet drops a command with an unknown escape, and turns one such as `\x24` into a `$` that systemd expands. A NUL, U+0080, or white space other than a space or tab at either end SHALL fail, because quadlet can drop or change it.

#### Scenario: Command with an empty word
- **WHEN** line 3 of `images/web/apps/a.yml` is `command: redis-server --save "" --appendonly no`
- **THEN** stead prints `images/web/apps/a.yml:3: command: want no empty word such as "", because quadlet cuts the command off there` and exits 1

#### Scenario: Command with an escape that quadlet does not know
- **WHEN** line 3 of `images/web/apps/a.yml` is `command: echo \$HOME`
- **THEN** stead prints `images/web/apps/a.yml:3: command: want a backslash only before a, b, f, n, r, t, v, s, \, " or '` and exits 1

#### Scenario: Command that ends in a no-break space
- **WHEN** line 3 of `images/web/apps/a.yml` is `command: "run a \_"`
- **THEN** stead prints `images/web/apps/a.yml:3: command: want no NUL or U+0080, and no white space other than a space or tab, such as a no-break space, at the start or end` and exits 1

### Requirement: Memory sizes
`memory` SHALL be a size that Podman reads: a number, whole or with a fraction, and an optional unit in either case, such as `256M`, `256mb`, `.5g` or plain bytes. Any other value SHALL fail. A size from 1 byte to under 1 MiB SHALL fail, because a number without a unit is in bytes. A size that comes to 0 SHALL pass and sets no limit.

#### Scenario: Memory that podman cannot read
- **WHEN** line 2 of `images/web/apps/a.yml` is `memory: lots`
- **THEN** stead prints `images/web/apps/a.yml:2: memory: want a size such as 256M, not "lots"` and exits 1

#### Scenario: Memory under 1 MiB
- **WHEN** line 2 of `images/web/apps/a.yml` is `memory: 256`
- **THEN** stead prints `images/web/apps/a.yml:2: memory: "256" is under 1 MiB; a number without a unit is in bytes, so write 256M for 256 MiB` and exits 1

#### Scenario: Memory sizes that podman reads
- **WHEN** an app sets `memory: 256mb`, another `memory: 268435456` and a third `memory: 0`
- **THEN** `stead check` exits 0

### Requirement: User
`user` SHALL be a user name or number, with an optional `:` and group name or number, such as `0`, `postgres` or `1000:1000`, with or without YAML quotes. A name SHALL hold only letters, digits, `_`, `.` and `-`, and SHALL NOT start with `.` or `-`. Any other value, an empty one included, SHALL fail.

#### Scenario: User that is not a name or number
- **WHEN** line 3 of `images/web/apps/a.yml` is `user: 1000 1000`
- **THEN** stead prints `images/web/apps/a.yml:3: user: want a name or number, with an optional :group, not "1000 1000"` and exits 1

### Requirement: Highest user number
A user or group number above 65535 in `user` SHALL fail, because Podman gives a container at most 65536 IDs. With `host_root: true` every number SHALL pass, because the container then runs with the host's own IDs.

#### Scenario: User number above 65535
- **WHEN** line 2 of `images/web/apps/a.yml` is `user: 70000`, and the app does not set `host_root`
- **THEN** stead prints `images/web/apps/a.yml:2: user: want a number of at most 65535, because podman gives a container at most 65536 IDs, not "70000"` and exits 1

### Requirement: Added capabilities
Each `cap_add` entry SHALL be `ALL` or the name of a capability in capabilities(7), in capitals, with or without `CAP_`. Any other entry, a null one included, SHALL fail at its line.

#### Scenario: Capability that does not exist
- **WHEN** a `cap_add` entry on line 5 of `images/web/apps/a.yml` is `NET_ADMINS`
- **THEN** stead prints `images/web/apps/a.yml:5: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "NET_ADMINS"` and exits 1

#### Scenario: Empty cap_add entry
- **WHEN** the `cap_add` list of `images/web/apps/a.yml` holds a bare `-` on lines 4 and 6 and `NET_ADMINS` on line 7
- **THEN** stead prints `images/web/apps/a.yml:4: cap_add: the entry is empty`, the same for line 6, and the failure of `NET_ADMINS` at line 7, and exits 1

### Requirement: Tmpfs entries
Each `tmpfs` entry SHALL be an absolute container path with optional `:options`, such as `/run` or `/run/app:size=64m,mode=1777`. An entry of another form, or with white space or a backslash, or a null entry, SHALL fail at its line. `$` and `%` SHALL reach Podman as written, because an option such as `size=50%` holds a `%`.

#### Scenario: Tmpfs with white space
- **WHEN** a `tmpfs` entry on line 5 of `images/web/apps/a.yml` is `/run/my app`
- **THEN** stead prints `images/web/apps/a.yml:5: tmpfs: want /path[:options] with no white space or backslash, not "/run/my app"` and exits 1

#### Scenario: Empty tmpfs entry
- **WHEN** a `tmpfs` entry on line 21 of `images/db/apps/forum.yml` is a bare `-`
- **THEN** stead prints `images/db/apps/forum.yml:21: tmpfs: the entry is empty` and exits 1

### Requirement: Tmpfs targets
A `tmpfs` path SHALL NOT be the target of a volume or of a `secrets` file entry of the same container, with or without a slash at its end. Podman does not start a container with a volume and a tmpfs on one path, and an empty tmpfs hides a secret.

#### Scenario: Tmpfs on a volume's path
- **WHEN** `images/web/apps/a.yml` has the volume `data:/data` and, on line 6, the `tmpfs` entry `/data`
- **THEN** stead prints `images/web/apps/a.yml:6: tmpfs: /data is also the target of data:/data` and exits 1

#### Scenario: Tmpfs on a file secret's path
- **WHEN** `images/web/apps/site.yml` has the `secrets` entry `site/KEY:/run/key` and, on line 20, the `tmpfs` entry `/run/key:mode=700`
- **THEN** stead prints `images/web/apps/site.yml:20: tmpfs: /run/key is also the target of site/KEY:/run/key` and exits 1

### Requirement: Raw quadlet lines
`quadlet` SHALL map `Unit`, `Container` or `Service` to a list of raw `Key=value` lines. A line SHALL fail when stead writes its key, with or without spaces around the `=`, except the keys the next requirements name. The list keys `After`, `Requires`, `EnvironmentFile`, `DropCapability`, `PodmanArgs` and `Secret` only add, so each SHALL fail when empty, which clears it. A line that holds a line break or ends in a backslash SHALL fail, because systemd joins it to the next line.

#### Scenario: Raw Volume= line
- **WHEN** a `quadlet` `Container` line in `images/web/apps/site.yml` on line 21 is `Volume=/srv:/srv`
- **THEN** stead prints `images/web/apps/site.yml:21: quadlet: Volume= is set by stead` and exits 1

### Requirement: Raw lines beside an app key
A raw `Container` line `Exec=` SHALL fail when the app sets `command`, and a raw `Container` line `User=` or `Group=` SHALL fail when the app sets `user`, because the raw line would win or mix with the key. Raw `AddCapability=` and `Tmpfs=` lines only add to `cap_add` and `tmpfs`, so each SHALL fail only when the app sets that key and the line is empty, which clears the list.

#### Scenario: Raw Exec= line beside command
- **WHEN** `images/web/apps/a.yml` sets `command: run`, and a `quadlet` `Container` line on line 6 is `Exec=other`
- **THEN** stead prints `images/web/apps/a.yml:6: quadlet: Exec= is set by the key command` and exits 1

### Requirement: Raw hardening lines
A raw `quadlet` line that sets `LockPersonality`, `RestrictRealtime`, `RestrictSUIDSGID` or `NoNewPrivileges` SHALL pass, because these are hardening defaults an app may turn off.

#### Scenario: Raw line that turns off a stead setting
- **WHEN** a `quadlet` `Service` line in `images/web/apps/site.yml` is `RestrictSUIDSGID=false`
- **THEN** `stead check` exits 0

### Requirement: Raw Network= lines
A raw `quadlet` line `Network=` SHALL pass when its value, up to the first `:`, ends in `.network`, because it adds a network to the app. Any other `Network=` value, an empty one included, SHALL fail.

#### Scenario: Raw line that adds a network
- **WHEN** a `quadlet` `Container` line in `images/web/apps/site.yml` is `Network=db.network`
- **THEN** `stead check` exits 0

#### Scenario: Raw Network= line that is not a .network unit
- **WHEN** a `quadlet` `Container` line in `images/web/apps/site.yml` on line 21 is `Network=host`
- **THEN** stead prints `images/web/apps/site.yml:21: quadlet: Network= must name a .network unit` and exits 1

### Requirement: PodmanArgs flags
A `PodmanArgs` line SHALL fail when it passes `--name`, `--pod`, `--userns`, `--security-opt no-new-privileges`, `--privileged` unless `=false`, `--memory`, `-m`, `--network`, `--net`, `-p`, `-P`, `--publish`, `--publish-all`, `-v`, `--volume`, `--mount` with `type=bind`, `--health-cmd`, `--pull` or `--cpus`. The value may follow `=`, come in the next word, or be attached to a short flag, as in `-m64G`. The check stops mistakes: it does not read quoting, escapes or bundled short flags.

#### Scenario: Raw PodmanArgs= line with --userns
- **WHEN** a `quadlet` `Container` line in `images/web/apps/site.yml` on line 21 is `PodmanArgs=--init --userns=keep-id`
- **THEN** stead prints `images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --userns, which is set by stead` and exits 1

#### Scenario: PodmanArgs flag that sets a stead key
- **WHEN** a `quadlet` `Container` line in `images/web/apps/site.yml` on line 21 is `PodmanArgs=--network=host`
- **THEN** stead prints `images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --network, which is set by stead` and exits 1

### Requirement: Pod keys
An app with `containers:` SHALL be a pod. Its top level SHALL hold only `containers`, `host_port`, `port`, `publish`, `network`, `rollback`, `autostart` and keys named after plugins that take app settings, because Podman publishes ports and joins networks on the pod. A member key (`image`, `health`, `memory`, `cpus`, `command`, `user`, `cap_add`, `tmpfs`, `volumes`, `env`, `secrets` or `quadlet`) at the top level SHALL fail. `containers` SHALL hold at least one member.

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
Each member SHALL hold only `name` (required), `image` (required), `health`, `memory` (required), `cpus`, `command`, `user`, `cap_add`, `tmpfs`, `volumes`, `env`, `secrets` and `quadlet`. Two members of one pod SHALL NOT have the same `name`. Members MAY name the same secret. stead SHALL check each member against its own lines, also when another member is null. A pod-level key on a member (`host_port`, `port`, `publish`, `network`, `rollback` or `autostart`) SHALL fail.

#### Scenario: Member sets host_port
- **WHEN** a member of the pod app `images/db/apps/forum.yml` sets `host_port: 8081` on line 9
- **THEN** stead prints `images/db/apps/forum.yml:9: host_port: set on the pod, not on a member` and exits 1

#### Scenario: Member sets port
- **WHEN** a member of the pod app `images/db/apps/forum.yml` sets `port: 5432` on line 20
- **THEN** stead prints `images/db/apps/forum.yml:20: port: set on the pod, not on a member` and exits 1

#### Scenario: Pod member without memory
- **WHEN** the member that starts on line 18 of `images/db/apps/forum.yml` has no `memory`
- **THEN** stead prints `images/db/apps/forum.yml:18: memory: required` and exits 1

#### Scenario: Null member before a member with a bad name
- **WHEN** the first member of `images/db/apps/forum.yml`, on line 2, is null and the second, on line 3, has `name: Bad`
- **THEN** stead prints the three `required` failures at line 2 and `images/db/apps/forum.yml:3: name: want lowercase letters, digits and dashes, starting with a letter or digit: Bad`, and exits 1

#### Scenario: Two members with one name
- **WHEN** two members of the pod app `images/db/apps/forum.yml` have `name: app`, the second on line 19
- **THEN** stead prints `images/db/apps/forum.yml:19: name: two members are named app` and exits 1

### Requirement: No host root in a pod
`host_root` SHALL fail on a pod and on a member, because a pod runs in its own user namespace.

#### Scenario: host_root on a pod
- **WHEN** line 2 of the pod app `images/db/apps/forum.yml` is `host_root: true`
- **THEN** stead prints `images/db/apps/forum.yml:2: host_root: not allowed in a pod` and exits 1

### Requirement: Names
An app's name, which is its file name without `.yml`, and a member's `name` SHALL hold only lowercase letters, digits and dashes, and SHALL start with a letter or a digit, because they become unit and container names.

#### Scenario: App name with an uppercase letter
- **WHEN** the repo holds the app file `images/web/apps/Cache.yml`
- **THEN** stead prints `images/web/apps/Cache.yml: app name: want lowercase letters, digits and dashes, starting with a letter or digit` and exits 1

### Requirement: Autostart and rollback default to true
An app with no `autostart` key SHALL start at boot, and an app with no `rollback` key SHALL roll the host back when it fails its boot check as an update. `autostart: false` and `rollback: false` SHALL be the opt-outs.

#### Scenario: Autostart and rollback default to true
- **WHEN** `images/web/apps/y.yml` sets neither `autostart` nor `rollback`, and an update is being tried
- **THEN** `y.container` holds `WantedBy=multi-user.target`, and the required boot check fails when `y.service` is not active
