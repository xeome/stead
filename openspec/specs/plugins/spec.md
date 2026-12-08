# plugins Specification

## Purpose
A plugin adds files, apps and units to the images that turn it on. A local plugin is a folder `plugins/<name>/` at the repo root; Caddy is built into stead. An image turns a plugin on under `plugins:` in its `image.yml`. This spec states the plugin format, when a plugin ships and what it adds. Caddy's own settings and files are in the caddy spec. A stable plugin format and checks on a local plugin's settings are not part of it.

## Requirements
### Requirement: Plugin folder
A local plugin SHALL be a folder `plugins/<name>/` that holds `plugin.yml` and MAY hold `apps/`, `templates/`, `rootfs/` and a `Containerfile` fragment. A missing `plugin.yml` SHALL fail as `<path>: missing`, and any other entry as `<path>: unexpected entry`.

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
`plugin.yml` SHALL hold only `app_settings` (true or false), `secrets` (a list of secret names), `check` (a list of units that the boot check requires) and `rollback` (true or false, true by default). Any other key SHALL fail.

#### Scenario: Unknown key in plugin.yml
- **WHEN** line 2 of `plugins/ntfy/plugin.yml` is `colour: blue`
- **THEN** stead prints `plugins/ntfy/plugin.yml:2: colour: unknown key` and exits 1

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
- **WHEN** image `web` lists `caddy`, and `images/web/apps/y.yml` sets `caddy: {domain: y.example.com}` on line 5 and `colour: blue` on line 6
- **THEN** stead prints only `images/web/apps/y.yml:6: colour: unknown key` and exits 1

#### Scenario: Layer app with a plugin key in an image that does not list it
- **WHEN** layer `base`, which image `web` imports, holds app `cache` with `caddy: {domain: cache.example.com}` on line 5, and `web` does not list `caddy`
- **THEN** stead prints `layers/base/apps/cache.yml:5: caddy: image web does not list plugin caddy` and exits 1

#### Scenario: Plugin key on a pod member
- **WHEN** image `db` lists `caddy`, and the member of pod app `forum` that starts on line 8 sets `caddy: {domain: forum.example.com}` on line 9
- **THEN** stead prints `images/db/apps/forum.yml:9: caddy: unknown key` and exits 1

### Requirement: Plugin key without a value
An app's key for a plugin SHALL hold a value. A key with no value SHALL fail as `<name>: settings required`, because only a key with settings turns the plugin on. Caddy's key reports `caddy: domain: required` instead, as the caddy spec states.

#### Scenario: Plugin key with no value
- **WHEN** plugin `ntfy` has `app_settings: true`, and line 5 of `images/web/apps/y.yml` is `ntfy:` with no value
- **THEN** stead prints `images/web/apps/y.yml:5: ntfy: settings required` and exits 1

### Requirement: When a plugin ships
A listed plugin SHALL ship in the image when its `app_settings` is false, or when an app of the image sets its key. A plugin that does not ship SHALL add nothing to the image.

#### Scenario: Plugin with app settings does not ship when no app sets its key
- **WHEN** image `web` lists `caddy`, and no app of `web` sets `caddy`
- **THEN** the image holds no file of Caddy

#### Scenario: Plugin with app settings ships when an app sets its key
- **WHEN** image `web` lists `caddy`, and app `y` sets `caddy: {domain: y.example.com}`
- **THEN** the image holds `/usr/share/stead/caddy/Caddyfile`

### Requirement: Plugin report
`stead build` SHALL print each listed plugin of an image as `<image>: <plugin> on: <reason>` or `<image>: <plugin> off: <reason>`.

#### Scenario: Plugin that no app turns on
- **WHEN** the user runs `stead build web`, `images/web/image.yml` lists `ntfy`, which has `app_settings: false`, and `caddy`, and no app of `web` sets `caddy`
- **THEN** stead prints `web: caddy off: no app sets caddy` and `web: ntfy on: listed in image.yml`

### Requirement: Plugin files come first
The `rootfs/` files, rendered templates and fragment of each plugin that ships SHALL come in build order before the layers, one level per plugin by name, so a layer or image file replaces a plugin's file. A plugin with no files and no fragment SHALL add no level. A plugin's apps SHALL use the app format and join the image's apps; a layer or image app of the same name SHALL replace the plugin's app, and two shipped plugins SHALL NOT hold an app of the same name.

#### Scenario: Shipped plugins come first in build order
- **WHEN** image `web`, which imports layer `base`, lists `ntfy`, and `plugins/ntfy/` holds `rootfs/etc/ntfy.conf` and a `Containerfile`
- **THEN** the levels are plugin `ntfy`, with `/etc/ntfy.conf` and that fragment, then layer `base`, then image `web`

#### Scenario: Image app replaces a plugin app
- **WHEN** image `web` lists `ntfy`, `plugins/ntfy/apps/` holds apps `y` and `bell`, and image `web` has its own app `y`
- **THEN** `y.container` runs the image's app `y`, and the image holds `bell.container`

### Requirement: Plugin templates
Each file under a plugin's `templates/` SHALL be a Go text/template, rendered to the same path in the image. A rendered template's path is generated, so a `rootfs/` file at that path under `/usr` SHALL fail. Beside Go's built-in functions, a template SHALL have `json`, which writes its argument as one line of JSON. A map key that is a number, a boolean or null becomes its string. Two keys of one map that read as the same string SHALL fail `stead check`, naming the map's path.

#### Scenario: rootfs file at a plugin template's path
- **WHEN** Caddy ships in image `web`, and layer `base` holds `rootfs/usr/share/stead/caddy/Caddyfile`
- **THEN** stead prints `layers/base/rootfs/usr/share/stead/caddy/Caddyfile: stead generates this file for image web` and exits 1

#### Scenario: Template writes nested settings as JSON
- **WHEN** image `web` lists `ntfy: {topic: example, monitors: [{url: http://y/health, every: 30}]}`, and `plugins/ntfy/templates/etc/ntfy/settings.json` holds `{{json .settings}}`
- **THEN** `/etc/ntfy/settings.json` holds `{"monitors":[{"every":30,"url":"http://y/health"}],"topic":"example"}`

#### Scenario: Template JSON with a number key
- **WHEN** image `web` lists `ntfy: {topic: example, codes: {200: up}}`, and `plugins/ntfy/templates/etc/ntfy/settings.json` holds `{{json .settings}}`
- **THEN** `/etc/ntfy/settings.json` holds `{"codes":{"200":"up"},"topic":"example"}`

#### Scenario: Template JSON with two keys that read the same
- **WHEN** image `web` lists `ntfy: {monitors: [{codes: {1: a, 1.0: b}}]}`, and `plugins/ntfy/templates/etc/ntfy/settings.json` holds `{{json .settings}}`
- **THEN** `stead check` reports a failure at `plugins/ntfy/templates/etc/ntfy/settings.json` that says `json: two keys in monitors[0].codes both read as "1"`, and exits 1

### Requirement: Template data
A template SHALL see `.image` (`name`, `address` and `data_root`), `.settings` (the plugin's settings in `image.yml`) and `.apps`, a list of every app of the image with `name`, `host_port` and the app's settings for each plugin key it sets. A template that reads a key that does not exist SHALL fail `stead check` at the template.

#### Scenario: Template sees the image and every app's plugin settings
- **WHEN** image `web` lists `ntfy` with `topic: example`, app `y` sets `caddy: {domain: y.example.com}`, and `plugins/ntfy/templates/etc/ntfy/apps.txt` prints the image's name, address, data root and topic, then each app's name and Caddy domain
- **THEN** `/etc/ntfy/apps.txt` holds `web registry.example.com/stead/web /var/lib/appdata example`, then `site`, `tunnel`, `x` and `y y.example.com`, one per line

#### Scenario: Template that reads a missing key fails
- **WHEN** `plugins/ntfy/templates/etc/x` reads `.settings.nope`, which the settings of `ntfy` do not hold
- **THEN** `stead check` reports a failure at `plugins/ntfy/templates/etc/x` and exits 1

### Requirement: Plugin units
The units in `check` of a plugin that ships SHALL be enabled by the shared build and reported as `<unit> on: plugin <name> checks it at boot`, except a unit that quadlet makes at boot, such as an app's service, which has no unit file to enable. They SHALL join the required boot check, or the wanted one when the plugin has `rollback: false`, and `greenboot-healthcheck.service` SHALL start after them.

#### Scenario: Plugin check units join the boot check
- **WHEN** Caddy ships in image `web`, whose plugin lists `check: [caddy.service]`
- **THEN** the boot check drop-in holds `After=site.service tunnel.service x.service y.service caddy.service`, and the required script fails when `caddy.service` is not active

#### Scenario: Plugin check unit with rollback: false
- **WHEN** `plugins/ntfy/plugin.yml` holds `check: [bell.service]` and `rollback: false`, and `bell.service` is not active
- **THEN** the required script passes, and the wanted script runs the alert runner with `bell.service` on its stdin

### Requirement: Plugin secrets
Every host of an image SHALL hold `secrets/<name>.env.sops` for each name in `secrets` of a plugin that ships in the image. A plugin that does not ship needs no secret.

#### Scenario: Local plugin secret missing on a host
- **WHEN** `plugins/ntfy/plugin.yml` holds `secrets: [alerts]`, image `web` lists `ntfy`, and its hosts `web1` and `web1-test` hold no `secrets/alerts.env.sops`
- **THEN** stead prints `hosts/web1-test/host.yml: secrets/alerts.env.sops: missing, plugin ntfy lists secret alerts` and the same for `hosts/web1/host.yml`, and exits 1

#### Scenario: Secret of a plugin that does not ship
- **WHEN** image `web` lists `caddy: {version: 2.10.2, secrets: [dns]}`, no app of `web` sets `caddy`, and no host holds `secrets/dns.env.sops`
- **THEN** `stead check` exits 0
