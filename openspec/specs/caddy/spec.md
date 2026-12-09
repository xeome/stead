# caddy Specification

## Purpose
Caddy is a plugin built into stead. An image turns it on with `plugins.caddy` in `image.yml`, and an app is fronted by Caddy when it sets `caddy:`. This spec states Caddy's settings, an app's site keys, how the shared build installs Caddy, the files it gets and how the boot check reads a fronted app.

## Requirements
### Requirement: Caddy settings
`plugins.caddy` in `image.yml` SHALL hold `version` (required, a Caddy release such as `2.10.2`), and MAY hold `modules` (a list of Go module paths, each pinned with `@` and a `vX.Y.Z` tag, which may carry a pre-release suffix, or a commit hash of 7 to 40 hex characters), `address_sets` (a map of set name to a list of CIDR ranges) and `secrets` (a list of secret names). Any other key SHALL fail.

#### Scenario: Caddy without a version
- **WHEN** line 9 of `images/web/image.yml` is `caddy: {modules: [github.com/example/mod@v1.0.0]}` under `plugins`
- **THEN** stead prints `images/web/image.yml:9: caddy: version: required` and exits 1

#### Scenario: Caddy version with a v
- **WHEN** line 9 of `images/web/image.yml` is `caddy: {version: v2.10.2}` under `plugins`
- **THEN** stead prints `images/web/image.yml:9: caddy: version: want a release such as 2.10.2, got v2.10.2` and exits 1

#### Scenario: Caddy module without a version
- **WHEN** the Caddy `modules` of `images/web/image.yml` on line 11 are `github.com/example/mod@v1.0.0` and `github.com/example/other`
- **THEN** stead prints `images/web/image.yml:11: caddy: modules: want path@version, got github.com/example/other` and exits 1

#### Scenario: Caddy module with a version that is not pinned
- **WHEN** line 11 of `images/web/image.yml` lists the Caddy module `github.com/example/a@latest`
- **THEN** stead prints `images/web/image.yml:11: caddy: modules: want a pinned version (a vX.Y.Z tag or a commit hash), got github.com/example/a@latest` and exits 1

#### Scenario: Address set with a bad range
- **WHEN** the Caddy address set `lan` of `images/web/image.yml` on line 12 is `[10.0.0.0/8, 10.0.0.0/33]`
- **THEN** stead prints `images/web/image.yml:12: caddy: address_sets: lan: not a CIDR range: 10.0.0.0/33` and exits 1

#### Scenario: Unknown Caddy setting
- **WHEN** line 11 of `images/web/image.yml` is `colour: blue` under `plugins.caddy`
- **THEN** stead prints `images/web/image.yml:11: colour: unknown key` and exits 1

### Requirement: Caddy site keys
An app's or a pod's `caddy` SHALL hold `domain` (required), and MAY hold `allow_from` (the name of an address set of the image) and `lines` (a list of raw Caddyfile lines for the site). Any other key SHALL fail. An app that sets `caddy` SHALL set `host_port`, which is the site's upstream.

#### Scenario: App fronted by Caddy
- **WHEN** image `web` lists `caddy: {version: 2.10.2}`, and its app `y`, on `host_port: 9000`, sets `caddy: {domain: y.example.com}`
- **THEN** `stead check` exits 0

#### Scenario: Pod fronted by Caddy
- **WHEN** image `db` lists `caddy`, and its pod app `forum` sets `caddy: {domain: forum.example.com}` at its top level
- **THEN** `stead check` exits 0

#### Scenario: Caddy site without a domain
- **WHEN** line 5 of `images/web/apps/y.yml` is `caddy: {lines: [encode gzip]}`
- **THEN** stead prints `images/web/apps/y.yml:5: caddy: domain: required` and exits 1

#### Scenario: Caddy site without host_port
- **WHEN** line 3 of `images/web/apps/cache.yml` is `caddy: {domain: cache.example.com}`, and the app has no `host_port`
- **THEN** stead prints `images/web/apps/cache.yml:3: host_port: required, because caddy is set` and exits 1

#### Scenario: allow_from that names no address set
- **WHEN** line 7 of `images/web/apps/y.yml` is `allow_from: lan` under `caddy`, and image `web` has no address set `lan`
- **THEN** stead prints `images/web/apps/y.yml:7: caddy: allow_from: image web has no address set lan` and exits 1

#### Scenario: Unknown key in a Caddy site
- **WHEN** line 7 of `images/web/apps/y.yml` is `colour: blue` under `caddy`
- **THEN** stead prints `images/web/apps/y.yml:7: colour: unknown key` and exits 1

### Requirement: Directives that run before allow_from
Caddy runs `redir`, `forward_auth`, `basic_auth` and `invoke` before the abort of an `allow_from` site, so outside requests reach such a directive at the top level of the site's `lines`. `stead check` SHALL warn of each one at its line, and the warning SHALL NOT fail the check. A directive inside a `handle` or `route` block SHALL NOT warn, because it runs after the abort. `stead check` does not read the per-host snippets, so a directive that an `import` brings into the site does not warn.

#### Scenario: Directive that runs before allow_from warns
- **WHEN** app `y` of image `web` sets `allow_from: lan`, and line 10 of `images/web/apps/y.yml` is the item `basic_auth {` of its `lines`
- **THEN** stead prints `images/web/apps/y.yml:10: caddy: lines: basic_auth runs before allow_from, so outside requests reach it; put it inside a handle block to keep them out` and exits 0

#### Scenario: Directive inside a handle block does not warn
- **WHEN** app `y` of image `web` sets `allow_from: lan`, and its `lines` hold `redir /old /new` inside a `handle /in/*` block
- **THEN** stead prints nothing and exits 0

### Requirement: Caddy in the shared image
When Caddy ships, the shared build SHALL install Fedora's `caddy` package, for its user and its unit, and copy over `/usr/bin/caddy` the binary that `xcaddy build v<version>` makes with each module, in a builder stage before the main `FROM`. The builder stage SHALL start `FROM docker.io/library/caddy:<version>-builder`, pinned to its digest as app images are.

#### Scenario: Caddy builder stage
- **WHEN** image `web` lists `caddy: {version: 2.10.2, modules: [github.com/example/mod@v1.0.0]}` and an app sets `caddy`
- **THEN** the shared Containerfile starts with `FROM docker.io/library/caddy@<digest> AS caddy` and `RUN CGO_ENABLED=0 xcaddy build v2.10.2 --with github.com/example/mod@v1.0.0 --output /usr/bin/caddy`, where the digest is that of `docker.io/library/caddy:2.10.2-builder`

#### Scenario: Shared image installs the caddy package
- **WHEN** Caddy ships in image `web`
- **THEN** the package step installs `caddy` and removes `/var/lib/caddy`, and `COPY --from=caddy /usr/bin/caddy /usr/bin/caddy` follows it before stead's host files

### Requirement: Caddy state folder and unit
When Caddy ships, the shared build SHALL remove `/var/lib/caddy` with the other package state, and the image SHALL hold `/usr/lib/tmpfiles.d/caddy.conf` that makes it, because bootc fills `/var` only when it installs a host. The build SHALL enable `caddy.service`.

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
Every host of an image in which Caddy ships SHALL hold `secrets/<name>.env.sops` for each name in `plugins.caddy.secrets`, because the secrets that Caddy needs depend on its modules.

#### Scenario: Plugin secret missing on a host
- **WHEN** image `web` lists `caddy: {version: 2.10.2, secrets: [dns]}`, app `y` sets `caddy`, and the hosts `web1` and `web1-test` hold no `secrets/dns.env.sops`
- **THEN** stead prints `hosts/web1-test/host.yml: secrets/dns.env.sops: missing, plugin caddy lists secret dns` and the same for `hosts/web1/host.yml`, and exits 1

### Requirement: Fronted app in the boot check
The boot check of an autostart app that sets `caddy` and no `health` SHALL poll `http://127.0.0.1:<host_port>/` as it polls a `health` URL, and SHALL take any status from 100 to 499 as healthy, because the app answers for a site and may answer a bare path with an error of the client.

#### Scenario: Caddy-fronted port answering 404 passes
- **WHEN** app `y` on `host_port: 9000` sets `caddy` and no `health`, and `http://127.0.0.1:9000/` answers 404
- **THEN** the required script exits 0

#### Scenario: Caddy-fronted port answering 503 fails
- **WHEN** `http://127.0.0.1:9000/` of the fronted app `y` answers 503 every time
- **THEN** the required script names the URL on stderr and exits 1

#### Scenario: Caddy-fronted port that does not answer fails
- **WHEN** nothing answers on `http://127.0.0.1:9000/` of the fronted app `y`
- **THEN** the required script exits 1

### Requirement: Caddy config check
A host build of an image in which Caddy ships SHALL run `caddy adapt --config /usr/share/stead/caddy/Caddyfile` on the host's final files, so that a bad site or host snippet fails the build.

#### Scenario: Host build runs caddy adapt
- **WHEN** Caddy ships in image `web` and stead builds host `web1`
- **THEN** the host build runs `caddy adapt --config /usr/share/stead/caddy/Caddyfile`
