# plugins Specification

## Purpose
A plugin adds files, apps, units, packages, a build stage and build checks to the images that turn it on. A local plugin is a folder `plugins/<name>/` at the repo root. A built-in plugin, such as Caddy, is a folder of the same format that ships inside stead. An image turns a plugin on under `plugins:` in its `image.yml`. This spec states the plugin format, when a plugin ships and what it adds. Caddy's own settings and files are in the caddy spec. A stable plugin format is not part of it. Neither is a check by stead on a plugin's settings: a plugin checks its own settings in its templates.

## Requirements
### Requirement: Plugin folder
A plugin SHALL be a folder that holds `plugin.yml` and MAY hold `apps/`, `templates/`, `rootfs/`, a `Containerfile` fragment and a `build.Containerfile`. A local plugin is the folder `plugins/<name>/`. A missing `plugin.yml` SHALL fail as `<path>: missing`, and any other entry as `<path>: unexpected entry`.

#### Scenario: Plugin folder without plugin.yml
- **WHEN** the repo holds `plugins/bell/templates/etc/bell` and no `plugins/bell/plugin.yml`
- **THEN** stead prints `plugins/bell/plugin.yml: missing` and exits 1

#### Scenario: Unexpected entry in a plugin folder
- **WHEN** the repo holds a file `plugins/ntfy/notes.txt`
- **THEN** stead prints `plugins/ntfy/notes.txt: unexpected entry` and exits 1

### Requirement: Plugin names
A local plugin SHALL NOT have the name of a plugin built into stead, or of an app or pod key, because an app's key for a plugin is the plugin's name.

#### Scenario: Local plugin with a built-in plugin's name
- **WHEN** the repo holds `plugins/caddy/plugin.yml`
- **THEN** stead prints `plugins/caddy: a built-in plugin has this name` and exits 1

#### Scenario: Plugin named after an app key
- **WHEN** the repo holds `plugins/network/plugin.yml`
- **THEN** stead prints `plugins/network: an app key has this name` and exits 1

### Requirement: plugin.yml keys
`plugin.yml` SHALL hold only `app_settings` (true or false), `secrets` (a list of secret names), `check` (a list of units that the boot check requires), `rollback` (true or false, true by default), `packages` (a list of Fedora packages), `build_checks` (a list of shell commands) and `probe` (true or false). Any other key SHALL fail, and so SHALL a value of another kind.

#### Scenario: Unknown key in plugin.yml
- **WHEN** line 2 of `plugins/ntfy/plugin.yml` is `colour: blue`
- **THEN** stead prints `plugins/ntfy/plugin.yml:2: colour: unknown key` and exits 1

#### Scenario: packages that is not a list
- **WHEN** line 3 of `plugins/proxy/plugin.yml` is `packages: nginx`
- **THEN** stead prints `plugins/proxy/plugin.yml:3: packages: want a list, got "nginx"` and exits 1

#### Scenario: build_checks entry that is not a string
- **WHEN** line 4 of `plugins/proxy/plugin.yml` is `build_checks: [[nginx, -t]]`
- **THEN** stead prints `plugins/proxy/plugin.yml:4: build_checks: want a string, got a list` and exits 1

### Requirement: Listed plugins exist
Each key of `plugins` in `image.yml` SHALL name a local or built-in plugin. Its value is the plugin's settings for that image.

#### Scenario: Image lists a plugin that does not exist
- **WHEN** line 9 of `images/web/image.yml` is the `plugins` entry `nope: {}` and there is no plugin `nope`
- **THEN** stead prints `images/web/image.yml:9: plugins: no plugin named nope` and exits 1

### Requirement: App keys of plugins
An app or a pod MAY set a top-level key named after a plugin whose `app_settings` is true; the value is the app's settings for that plugin. The image of the app SHALL list that plugin, and stead check SHALL report a failure at the key for each image that does not. A key for a plugin that does not exist or has `app_settings: false`, and a plugin key on a pod member, SHALL fail as an unknown key. Every other app key SHALL keep its own check and its own line.

#### Scenario: App key of a plugin without app settings
- **WHEN** line 3 of `images/web/apps/y.yml` is `ntfy: {priority: 5}` and plugin `ntfy` has `app_settings: false`
- **THEN** stead prints `images/web/apps/y.yml:3: ntfy: unknown key` and exits 1

#### Scenario: Unknown app key after a plugin key
- **WHEN** image `web` lists plugin `bell`, which has `app_settings: true`, and `images/web/apps/y.yml` sets `bell: {sound: ding}` on line 5 and `colour: blue` on line 6
- **THEN** stead prints only `images/web/apps/y.yml:6: colour: unknown key` and exits 1

#### Scenario: Layer app with a plugin key in an image that does not list it
- **WHEN** plugin `bell` has `app_settings: true`, layer `base`, which image `web` imports, holds app `cache` with `bell: {sound: ding}` on line 5, and `web` does not list `bell`
- **THEN** stead prints `layers/base/apps/cache.yml:5: bell: image web does not list plugin bell` and exits 1

#### Scenario: Plugin key on a pod member
- **WHEN** image `db` lists plugin `bell`, which has `app_settings: true`, and the member of pod app `forum` that starts on line 8 sets `bell: {sound: ding}` on line 9
- **THEN** stead prints `images/db/apps/forum.yml:9: bell: unknown key` and exits 1

### Requirement: Plugin key without a value
An app's key for a plugin SHALL hold a value. A key with no value SHALL fail as `<name>: settings required`, because only a key with settings turns the plugin on.

#### Scenario: Plugin key with no value
- **WHEN** plugin `ntfy` has `app_settings: true`, and line 5 of `images/web/apps/y.yml` is `ntfy:` with no value
- **THEN** stead prints `images/web/apps/y.yml:5: ntfy: settings required` and exits 1

### Requirement: When a plugin ships
A listed plugin SHALL ship in the image when its `app_settings` is false, or when an app of the image sets its key. A plugin that does not ship SHALL add nothing to the image.

#### Scenario: Plugin with app settings does not ship when no app sets its key
- **WHEN** plugin `bell` has `app_settings: true` and holds `templates/etc/bell/apps`, image `web` lists `bell`, and no app of `web` sets `bell`
- **THEN** the image holds no `/etc/bell/apps`

#### Scenario: Plugin with app settings ships when an app sets its key
- **WHEN** plugin `bell` has `app_settings: true` and holds `templates/etc/bell/apps`, image `web` lists `bell`, and app `y` sets `bell: {sound: ding}`
- **THEN** the image holds `/etc/bell/apps`

### Requirement: Plugin report
`stead build` SHALL print each listed plugin of an image as `<image>: <plugin> on: <reason>` or `<image>: <plugin> off: <reason>`.

#### Scenario: Plugin that no app turns on
- **WHEN** the user runs `stead build web`, `images/web/image.yml` lists `ntfy`, which has `app_settings: false`, and `bell`, which has `app_settings: true`, and no app of `web` sets `bell`
- **THEN** stead prints `web: bell off: no app sets bell` and `web: ntfy on: listed in image.yml`

### Requirement: Plugin files come first
The `rootfs/` files, rendered templates and fragment of each plugin that ships SHALL come in build order before the layers, one level per plugin by name, so a layer or image file replaces a plugin's file. A plugin with no files, no fragment and no build stage SHALL add no level. A plugin's apps SHALL use the app format and join the image's apps; a layer or image app of the same name SHALL replace the plugin's app, and two shipped plugins SHALL NOT hold an app of the same name.

#### Scenario: Shipped plugins come first in build order
- **WHEN** image `web`, which imports layer `base`, lists `ntfy`, and `plugins/ntfy/` holds `rootfs/etc/ntfy.conf` and a `Containerfile`
- **THEN** the levels are plugin `ntfy`, with `/etc/ntfy.conf` and that fragment, then layer `base`, then image `web`

#### Scenario: Image app replaces a plugin app
- **WHEN** image `web` lists `ntfy`, `plugins/ntfy/apps/` holds apps `y` and `bell`, and image `web` has its own app `y`
- **THEN** `y.container` runs the image's app `y`, and the image holds `bell.container`

### Requirement: Plugin packages
The shared build SHALL install the `packages` of each plugin that ships in its one package step, beside the packages that every shared image holds.

#### Scenario: Plugin packages join the package step
- **WHEN** plugin `proxy`, which ships in image `edge`, holds `packages: [nginx, "nginx(abi)"]`
- **THEN** the package step of the shared build installs `greenboot`, `nginx` and `nginx(abi)` with one `dnf install`

### Requirement: Plugin build stage
A plugin's `build.Containerfile` SHALL be a template with the data and functions of the plugin's templates, and the one place in a repo for a `FROM`. For each plugin that ships, the shared Containerfile SHALL hold its rendered text before the final `FROM`, by plugin name, so that the plugin's fragment can copy from the stage. A failure to render it, such as an image that `pin` cannot resolve, SHALL be reported at the file.

#### Scenario: Plugin build stage comes before the final FROM
- **WHEN** `plugins/proxy/build.Containerfile` holds `FROM {{pin (printf "docker.io/library/nginx:%s" .settings.version)}} AS proxy` and `RUN nginx -V 2>/build-info`, and `proxy` ships in image `edge`, which lists it with `version: "1.27"`
- **THEN** the shared Containerfile starts with `FROM docker.io/library/nginx@<digest> AS proxy`, `RUN nginx -V 2>/build-info` and `FROM quay.io/fedora/fedora-bootc:44`, where the digest is that of `docker.io/library/nginx:1.27`

#### Scenario: Build stage image that cannot be pinned
- **WHEN** `proxy` ships in image `edge`, and skopeo answers `no such tag` for `docker.io/library/nginx:1.27`
- **THEN** stead reports a failure at `plugins/proxy/build.Containerfile` that ends in `no such tag`

### Requirement: Plugin build checks
A host build SHALL run each command in `build_checks` of each plugin that ships in the image, by plugin name, on the host's final files. A command that fails SHALL fail the build with the line `stead: plugin <name>: build check failed: <command>`.

#### Scenario: Host build runs the plugin's build checks
- **WHEN** plugin `proxy`, which ships in image `edge`, holds `build_checks: ["nginx -t -q"]`, and stead builds host `edge1`
- **THEN** the host build runs `nginx -t -q`

#### Scenario: Failing build check fails the host build
- **WHEN** `nginx -t -q` exits 1 in the build of host `edge1`
- **THEN** the build prints `stead: plugin proxy: build check failed: nginx -t -q` and fails

#### Scenario: Build check of two commands whose first fails
- **WHEN** plugin `proxy` holds `build_checks: ["false; true"]`, and stead builds host `edge1`
- **THEN** the build prints `stead: plugin proxy: build check failed: false; true` and fails

### Requirement: Plugin probe
The boot check of an autostart app that sets no `health`, and that sets the key of a plugin with `probe: true` that ships in the image, SHALL poll `http://127.0.0.1:<host_port>/` as it polls a `health` URL, and SHALL take any status from 100 to 499 as healthy, because the plugin answers for the app, and the app may answer a bare path with an error of the client. An app that sets the key of such a plugin SHALL set `host_port`.

#### Scenario: Probed app answering 404 passes
- **WHEN** plugin `proxy` has `probe: true`, app `site` of image `edge`, on `host_port: 8080`, sets `proxy` and no `health`, and `http://127.0.0.1:8080/` answers 404
- **THEN** the required script exits 0

#### Scenario: Probed app answering 503 fails
- **WHEN** `http://127.0.0.1:8080/` of the probed app `site` answers 503 every time while an update is being tried
- **THEN** the required script names the URL on stderr and exits 1

#### Scenario: Probed app that does not answer fails
- **WHEN** nothing answers on `http://127.0.0.1:8080/` of the probed app `site` while an update is being tried
- **THEN** the required script exits 1

#### Scenario: App with health is not probed on its host_port
- **WHEN** app `site` of image `edge` sets `proxy` and `health: http://127.0.0.1:8080/health`
- **THEN** the required script polls `http://127.0.0.1:8080/health` and not `http://127.0.0.1:8080/`

#### Scenario: Probe plugin app without host_port
- **WHEN** line 4 of `images/edge/apps/site.yml` is `proxy: {server_name: site.example.com}`, and the app has no `host_port`
- **THEN** stead prints `images/edge/apps/site.yml:4: host_port: required, because proxy is set` and exits 1

### Requirement: Plugin templates
Each file under a plugin's `templates/` SHALL be a Go text/template, rendered to the same path in the image. A rendered template's path is generated, so a `rootfs/` file at that path under `/usr` SHALL fail. Beside Go's built-in functions, a template SHALL have `json`, which writes its argument as one line of JSON, `pin`, which gives an image reference pinned to its digest as app images are, and `fail`, which stops the template with a message.

#### Scenario: rootfs file at a plugin template's path
- **WHEN** `ntfy`, which holds `templates/usr/share/ntfy/topic`, ships in image `web`, and layer `base` holds `rootfs/usr/share/ntfy/topic`
- **THEN** stead prints `layers/base/rootfs/usr/share/ntfy/topic: stead generates this file for image web` and exits 1

#### Scenario: Template writes nested settings as JSON
- **WHEN** image `web` lists `ntfy: {topic: example, monitors: [{url: http://y/health, every: 30}]}`, and `plugins/ntfy/templates/etc/ntfy/settings.json` holds `{{json .settings}}`
- **THEN** `/etc/ntfy/settings.json` holds `{"monitors":[{"every":30,"url":"http://y/health"}],"topic":"example"}`

#### Scenario: Template pins an image
- **WHEN** `plugins/ntfy/templates/etc/ntfy/image` holds `{{pin "nginx:1.27"}}`
- **THEN** `/etc/ntfy/image` holds `docker.io/library/nginx@<digest>`, where the digest is that of `nginx:1.27`

### Requirement: Template JSON keys
In the output of `json`, a map key that is a number, a boolean or null SHALL become its string. Two keys of one map that read as the same string SHALL fail `stead check`, naming the map's path.

#### Scenario: Template JSON with a number key
- **WHEN** image `web` lists `ntfy: {topic: example, codes: {200: up}}`, and `plugins/ntfy/templates/etc/ntfy/settings.json` holds `{{json .settings}}`
- **THEN** `/etc/ntfy/settings.json` holds `{"codes":{"200":"up"},"topic":"example"}`

#### Scenario: Template JSON with two keys that read the same
- **WHEN** image `web` lists `ntfy: {monitors: [{codes: {1: a, 1.0: b}}]}`, and `plugins/ntfy/templates/etc/ntfy/settings.json` holds `{{json .settings}}`
- **THEN** `stead check` reports a failure at `plugins/ntfy/templates/etc/ntfy/settings.json` that says `json: two keys in monitors[0].codes both read as "1"`, and exits 1

### Requirement: Template data
A template SHALL see `.image` (`name`, `address` and `data_root`), `.settings` (the plugin's settings in `image.yml`) and `.apps`, a list of every app of the image with `name`, `host_port` and the app's settings for each plugin key it sets. A template that reads a key that does not exist SHALL fail `stead check` at the template.

#### Scenario: Template sees the image and every app's plugin settings
- **WHEN** image `web` lists `ntfy` with `topic: example` and `bell`, which has `app_settings: true`, app `y` sets `bell: {sound: ding}`, and `plugins/ntfy/templates/etc/ntfy/apps.txt` prints the image's name, address, data root and topic, then each app's name and bell sound
- **THEN** `/etc/ntfy/apps.txt` holds `web registry.example.com/stead/web /var/lib/appdata example`, then `site`, `tunnel`, `x` and `y ding`, one per line

#### Scenario: Template that reads a missing key fails
- **WHEN** `plugins/ntfy/templates/etc/x` reads `.settings.nope`, which the settings of `ntfy` do not hold
- **THEN** `stead check` reports a failure at `plugins/ntfy/templates/etc/x` and exits 1

### Requirement: Template fail
A template that calls `fail` SHALL fail `stead check`, which SHALL print each line of the message as `images/<name>/image.yml: <line>`, for the image it renders, because the message is about that image's settings and apps. A line SHALL print once for an image, however many files give it. A plugin's other files SHALL still render and report. Any other error of a built-in plugin's file SHALL be reported at `images/<name>/image.yml` too, because the file is in no repo.

#### Scenario: Template fail reports its message for the image
- **WHEN** a template of plugin `proxy` calls `fail` with `proxy: app site: server_name: required` for an app without `server_name`, and app `site` of image `edge` sets `proxy: {upstream: site}`
- **THEN** stead prints `images/edge/image.yml: proxy: app site: server_name: required` and exits 1

#### Scenario: Identical fail lines print once
- **WHEN** `plugins/ntfy/templates/etc/x` calls `fail` with the line `ntfy: same` twice, and `plugins/ntfy/templates/etc/z` calls `fail` with `ntfy: same`
- **THEN** `stead check` reports `ntfy: same` once

#### Scenario: Template error of a built-in plugin
- **WHEN** the file `templates/etc/x` of a built-in plugin `bell` reads `.settings.nope`, which the settings of `bell` in image `web` do not hold
- **THEN** `stead check` reports a failure at `images/web/image.yml` that starts `plugin bell: templates/etc/x:`

### Requirement: Template fail with no message
A `fail` message with no line that holds text SHALL still fail `stead check`, which SHALL print `images/<name>/image.yml: plugin <plugin>: <file>: fail called with no message`, because a call that printed nothing would drop the file and pass the check.

#### Scenario: Template fail with no message
- **WHEN** `plugins/ntfy/templates/etc/x` of image `web` calls `fail` with an empty message
- **THEN** `stead check` prints `images/web/image.yml: plugin ntfy: templates/etc/x: fail called with no message` and exits 1

### Requirement: Plugin units
The units in `check` of a plugin that ships SHALL be enabled by the shared build and reported as `<unit> on: plugin <name> checks it at boot`, except a unit that quadlet makes at boot, such as an app's service, which has no unit file to enable. They SHALL join the required boot check, or the wanted one when the plugin has `rollback: false`, and `greenboot-healthcheck.service` SHALL start after them. A unit in the required one SHALL roll the host back when it fails its boot check as an update.

#### Scenario: Plugin check units join the boot check
- **WHEN** `plugins/ntfy/plugin.yml` holds `check: [ntfy.service]`, and `ntfy` ships in image `web`
- **THEN** the boot check drop-in holds `After=site.service tunnel.service x.service y.service ntfy.service`, and the required script exits 1 when `ntfy.service` is not active while an update is being tried

#### Scenario: Plugin check unit with rollback: false
- **WHEN** `plugins/ntfy/plugin.yml` holds `check: [bell.service]` and `rollback: false`, and `bell.service` is not active
- **THEN** the required script passes, and the wanted script runs the alert runner with `bell.service` on its stdin

### Requirement: Plugin secrets
Every host of an image SHALL hold `secrets/<name>.env.sops` for each secret name of a plugin that ships in the image: the names in `secrets` of its `plugin.yml`, and the names in the `secrets` key of its settings in `image.yml`, because the secrets a plugin needs can depend on its settings. That key is the one settings key that stead reads, and it SHALL be a list of names. A plugin that does not ship needs no secret.

#### Scenario: Local plugin secret missing on a host
- **WHEN** `plugins/ntfy/plugin.yml` holds `secrets: [alerts]`, image `web` lists `ntfy`, and its hosts `web1` and `web1-test` hold no `secrets/alerts.env.sops`
- **THEN** stead prints `hosts/web1-test/host.yml: secrets/alerts.env.sops: missing, plugin ntfy lists secret alerts` and the same for `hosts/web1/host.yml`, and exits 1

#### Scenario: Image-level plugin secret missing on a host
- **WHEN** image `edge` lists `proxy` with `secrets: [tls]`, `proxy` ships, and its host `edge1` holds no `secrets/tls.env.sops`
- **THEN** stead prints `hosts/edge1/host.yml: secrets/tls.env.sops: missing, plugin proxy lists secret tls` and exits 1

#### Scenario: Image-level secrets that is not a list
- **WHEN** line 6 of `images/edge/image.yml` is `secrets: tls` under `plugins.proxy`
- **THEN** stead prints `images/edge/image.yml:6: secrets: want a list, got "tls"` and exits 1

#### Scenario: Secret of a plugin that does not ship
- **WHEN** `plugins/bell/plugin.yml` holds `app_settings: true` and `secrets: [chime]`, image `web` lists `bell: {secrets: [dns]}`, no app of `web` sets `bell`, and no host holds `secrets/chime.env.sops` or `secrets/dns.env.sops`
- **THEN** `stead check` exits 0
