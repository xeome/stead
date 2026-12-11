# caddy Specification

## Purpose
Caddy is a plugin built into stead, in the plugin format of the plugins spec. An image turns it on with `plugins.caddy` in `image.yml`, and an app is fronted by Caddy when it sets `caddy:`. This spec states Caddy's settings, an app's site keys, the checks that Caddy's own files make on them, how the shared build installs Caddy, the files it gets and how the boot check reads a fronted app. `stead check` does not read three things. A `version` that is no Caddy release fails the build, where stead pins the builder image. An address range that is not a CIDR range fails `caddy validate` when `caddy.service` starts, so the boot check fails. In a site with `allow_from`, Caddy runs `redir`, `forward_auth`, `basic_auth` and `invoke` before the abort of outside requests, so such a directive at the top level of the site's `lines` answers them; inside a `handle` or `route` block it runs after the abort.

## Requirements
### Requirement: Caddy settings
`plugins.caddy` in `image.yml` SHALL hold `version` (required, a Caddy release such as `2.10.2`), and MAY hold `modules` (a list of Go module paths, each with `@` and a version), `address_sets` (a map of set name to a list of CIDR ranges) and `secrets` (a list of secret names). When Caddy ships, `stead check` SHALL fail on settings that are not a map, a missing `version`, any other key and a value of the wrong kind, each printed as `images/<name>/image.yml: caddy: <message>`.

#### Scenario: Caddy without a version
- **WHEN** image `web` lists `caddy: {modules: [github.com/example/mod@v1.0.0]}`, and app `y` sets `caddy: {domain: y.example.com}`
- **THEN** stead prints `images/web/image.yml: caddy: version: required` and exits 1

#### Scenario: Unknown Caddy setting
- **WHEN** image `web` lists `caddy: {version: 2.10.2, colour: blue}`, and app `y` sets `caddy: {domain: y.example.com}`
- **THEN** stead prints `images/web/image.yml: caddy: colour: unknown key` and exits 1

#### Scenario: Caddy settings that are not a map
- **WHEN** image `web` lists `caddy: 2.10.2`, and app `y` sets `caddy: {domain: y.example.com}`
- **THEN** stead prints `images/web/image.yml: caddy: want a map` and exits 1

#### Scenario: Caddy settings are checked only when Caddy ships
- **WHEN** image `web` lists `caddy: {colour: blue}`, and no app of `web` sets `caddy`
- **THEN** `stead check` exits 0

### Requirement: Caddy modules are pinned
Each of Caddy's `modules` SHALL be pinned with `@` and a `vX.Y.Z` tag, which may carry a pre-release suffix, or a commit hash of 7 to 40 hex characters, because any other version builds whatever is newest. The builder stage of the shared build SHALL check each module before it runs `xcaddy`, and on a module that is not pinned SHALL print `caddy: modules: <message>, got <module>` and fail the build.

#### Scenario: Caddy module without a version
- **WHEN** Caddy ships in image `web` with the modules `github.com/example/first@v1.0.0` and `github.com/example/other`
- **THEN** the builder stage prints `caddy: modules: want path@version, got github.com/example/other` and fails, and does not run `xcaddy`

#### Scenario: Caddy module with a version that is not pinned
- **WHEN** Caddy ships in image `web` with the modules `github.com/example/first@v1.0.0` and `github.com/example/a@latest`
- **THEN** the builder stage prints `caddy: modules: want a pinned version (a vX.Y.Z tag or a commit hash), got github.com/example/a@latest` and fails, and does not run `xcaddy`

### Requirement: Caddy site keys
An app's or a pod's `caddy` SHALL hold `domain` (required), and MAY hold `allow_from` (the name of an address set of the image) and `lines` (a list of raw Caddyfile lines). An app that sets `caddy` SHALL set `host_port`, the site's upstream. `stead check` SHALL fail on a `caddy` that is not a map, a missing `domain`, any other key, a value of the wrong kind and an `allow_from` that names no address set, each as `images/<name>/image.yml: caddy: app <app>: <message>`, for every bad app.

#### Scenario: App fronted by Caddy
- **WHEN** image `web` lists `caddy: {version: 2.10.2}`, and its app `y`, on `host_port: 9000`, sets `caddy: {domain: y.example.com}`
- **THEN** `stead check` exits 0

#### Scenario: Pod fronted by Caddy
- **WHEN** image `db` lists `caddy`, and its pod app `forum` sets `caddy: {domain: forum.example.com}` at its top level
- **THEN** `stead check` exits 0

#### Scenario: Caddy site without a domain
- **WHEN** app `y` of image `web` sets `caddy: {lines: [encode gzip]}`
- **THEN** stead prints `images/web/image.yml: caddy: app y: domain: required` and exits 1

#### Scenario: Caddy site without host_port
- **WHEN** line 3 of `images/web/apps/cache.yml` is `caddy: {domain: cache.example.com}`, and the app has no `host_port`
- **THEN** stead prints `images/web/apps/cache.yml:3: host_port: required, because caddy is set` and exits 1

#### Scenario: allow_from that names no address set
- **WHEN** app `y` of image `web` sets `allow_from: lan` under `caddy`, and image `web` has no address set `lan`
- **THEN** stead prints `images/web/image.yml: caddy: app y: allow_from: image web has no address set lan` and exits 1

#### Scenario: Unknown key in a Caddy site
- **WHEN** app `y` of image `web` sets `allwo_from: lan` under `caddy`
- **THEN** stead prints `images/web/image.yml: caddy: app y: allwo_from: unknown key` and exits 1

#### Scenario: App caddy key that is not a map
- **WHEN** app `y` of image `web` sets `caddy: y.example.com`
- **THEN** stead prints `images/web/image.yml: caddy: app y: want a map` and exits 1

#### Scenario: Two bad Caddy sites
- **WHEN** app `x` of image `web` sets `caddy: {lines: [encode gzip]}`, and app `y` sets `caddy: {domain: y.example.com, colour: blue}`
- **THEN** stead prints `images/web/image.yml: caddy: app x: domain: required` and `images/web/image.yml: caddy: app y: colour: unknown key`, and exits 1

### Requirement: Caddy in the shared image
When Caddy ships, the shared build SHALL install Fedora's `caddy` package, for its user and its unit, in the package step, and SHALL copy over `/usr/bin/caddy` the binary that `xcaddy build v<version>` makes with each module, in a builder stage before the final `FROM`. The builder stage SHALL start `FROM docker.io/library/caddy:<version>-builder`, pinned to its digest as app images are. The copy SHALL come after stead's host files.

#### Scenario: Caddy builder stage
- **WHEN** image `web` lists `caddy: {version: 2.10.2, modules: [github.com/example/mod@v1.0.0]}` and an app sets `caddy`
- **THEN** the shared Containerfile starts with `FROM docker.io/library/caddy@<digest> AS caddy`, where the digest is that of `docker.io/library/caddy:2.10.2-builder`, and the stage runs `CGO_ENABLED=0 xcaddy build v2.10.2 --with github.com/example/mod@v1.0.0 --output /usr/bin/caddy`

#### Scenario: Shared image installs the caddy package
- **WHEN** Caddy ships in image `web`
- **THEN** the package step installs `caddy`, and `COPY --from=caddy /usr/bin/caddy /usr/bin/caddy` follows stead's host files

### Requirement: Caddy state folder and unit
When Caddy ships, the shared build SHALL remove `/var/lib/caddy`, which the package makes, and the image SHALL hold `/usr/lib/tmpfiles.d/caddy.conf` that makes it, because bootc fills `/var` only when it installs a host. The build SHALL enable `caddy.service`.

#### Scenario: Caddy is enabled
- **WHEN** Caddy ships in image `web`
- **THEN** the shared build enables `caddy.service`, and stead prints `web: caddy.service on: plugin caddy checks it at boot`

### Requirement: Caddyfile
When Caddy ships, the image SHALL hold `/usr/share/stead/caddy/Caddyfile`. Its first line SHALL import `/etc/stead/caddy/*`, the folder of per-host snippets. It SHALL hold one site block per app that sets `caddy`, by app name, that proxies to `127.0.0.1:<host_port>`, aborts a request from outside the `allow_from` set when the site names one, in a `handle` block that comes before the site's `handle` and `route` lines, and holds the site's `lines`.

#### Scenario: Caddyfile with a site per fronted app
- **WHEN** image `web` has the address set `lan: [10.0.0.0/8, 192.168.0.0/16]`, app `x` on `host_port: 9001` sets `caddy: {domain: x.example.com}`, and app `y` on `host_port: 9000` sets `domain: y.example.com`, `allow_from: lan` and `lines: [encode gzip, header X-Site y]`
- **THEN** the Caddyfile holds the import line, then `x.example.com` with only `reverse_proxy 127.0.0.1:9001`, then `y.example.com` with `@outside not remote_ip 10.0.0.0/8 192.168.0.0/16`, `handle @outside { abort }`, `encode gzip`, `header X-Site y` and `reverse_proxy 127.0.0.1:9000`

#### Scenario: An allow_from site refuses outside requests even when its lines hold handle or route
- **WHEN** app `y` of image `web` sets `allow_from: lan`, with `lan: [10.0.0.0/8]`, and its `lines` hold a `handle /in/*` block and a `route /r/*` block
- **THEN** `caddy adapt` of the Caddyfile gives the site a first route that aborts a request from outside `10.0.0.0/8`, before the routes of `/in/*` and `/r/*`

#### Scenario: Host network app behind Caddy
- **WHEN** app `tunnel` of image `web` sets `network: host`, `host_port: 2007` and `caddy: {domain: tunnel.example.com}`
- **THEN** `tunnel.container` holds `Network=host` and no `PublishPort=` line, and the Caddyfile proxies `tunnel.example.com` to `127.0.0.1:2007`

### Requirement: Caddy unit
When Caddy ships, the image SHALL hold a drop-in `/usr/lib/systemd/system/caddy.service.d/50-stead.conf` that sets `ExecStartPre=`, `ExecStart=` and `ExecReload=` to `caddy validate`, `caddy run` and `caddy reload --force` on the Caddyfile, without `--environ`, because that prints the secrets to the journal. For each name in `plugins.caddy.secrets` it SHALL load `/run/stead/secrets/<name>.env`, and then require and start after `stead-secrets.service`.

#### Scenario: Caddy drop-in runs the stead Caddyfile without --environ
- **WHEN** image `web` lists `caddy: {version: 2.10.2, secrets: [dns, mail]}` and Caddy ships
- **THEN** the drop-in holds `Requires=stead-secrets.service`, `After=stead-secrets.service`, `ExecStart=/usr/bin/caddy run --config /usr/share/stead/caddy/Caddyfile`, `EnvironmentFile=/run/stead/secrets/dns.env` and `EnvironmentFile=/run/stead/secrets/mail.env`, and no `--environ`

### Requirement: Caddy secrets
Every host of an image in which Caddy ships SHALL hold `secrets/<name>.env.sops` for each name in `plugins.caddy.secrets`, the `secrets` settings key of the plugins spec, because the secrets that Caddy needs depend on its modules.

#### Scenario: Plugin secret missing on a host
- **WHEN** image `web` lists `caddy: {version: 2.10.2, secrets: [dns]}`, app `y` sets `caddy`, and the hosts `web1` and `web1-test` hold no `secrets/dns.env.sops`
- **THEN** stead prints `hosts/web1-test/host.yml: secrets/dns.env.sops: missing, plugin caddy lists secret dns` and the same for `hosts/web1/host.yml`, and exits 1

### Requirement: Fronted app in the boot check
Caddy SHALL be a plugin with `probe: true`, so the boot check of an autostart app that sets `caddy` and no `health` polls `http://127.0.0.1:<host_port>/` and takes any status from 100 to 499 as healthy, as the plugins spec states.

#### Scenario: Fronted app is probed on its host_port
- **WHEN** app `y` of image `web`, on `host_port: 9000`, sets `caddy` and no `health`
- **THEN** the required script polls `http://127.0.0.1:9000/`

### Requirement: Caddy config check
A host build of an image in which Caddy ships SHALL run `caddy adapt --config /usr/share/stead/caddy/Caddyfile` on the host's final files, as a build check of the plugins spec, so that a bad site or host snippet fails the build.

#### Scenario: Host build runs caddy adapt
- **WHEN** Caddy ships in image `web` and stead builds host `web1`
- **THEN** the host build runs `caddy adapt --config /usr/share/stead/caddy/Caddyfile`
