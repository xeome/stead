# repo-layout Specification

## Purpose
A stead repo is a folder tree of layers, images and hosts. This spec states which entries stead reads, which it requires, and how an image gathers its apps from the layers it imports.

## Requirements
### Requirement: Root entries
A stead repo SHALL have a `stead.yml` file at its root. `layers/`, `images/` and `hosts/` SHALL be optional folders. stead SHALL ignore every other root entry, `plugins/` included, so a repo can keep folders of its own.

#### Scenario: Missing stead.yml
- **WHEN** the repo has no `stead.yml` and the user runs `stead check`
- **THEN** stead prints `stead.yml: missing` and exits 1

#### Scenario: Other root entries are ignored
- **WHEN** the repo root holds `README.md`, `tests/smoke.sh` and `plugins/ntfy/plugin.yml`
- **THEN** `stead check` reports nothing for them and exits 0

### Requirement: Kind folders hold folders
Every entry directly under `layers/`, `images/` or `hosts/` whose name does not start with a dot SHALL be a folder. A file there SHALL fail as `<path>: not a folder`.

#### Scenario: A file under hosts
- **WHEN** the repo holds a file `hosts/web.yml` beside the host folders
- **THEN** stead prints `hosts/web.yml: not a folder` and exits 1

### Requirement: Required files
Each `images/<name>/` folder SHALL hold `image.yml`, and each `hosts/<name>/` folder SHALL hold `host.yml`. A missing one SHALL fail as `<path>: missing`.

#### Scenario: Image without image.yml
- **WHEN** the folder `images/db/` has no `image.yml`
- **THEN** stead prints `images/db/image.yml: missing` and exits 1

#### Scenario: Host without host.yml
- **WHEN** the folder `hosts/db1/` has no `host.yml`
- **THEN** stead prints `hosts/db1/host.yml: missing` and exits 1

### Requirement: Allowed entries
A layer folder SHALL hold only `apps/`, `rootfs/` and `Containerfile`. An image folder SHALL hold only `image.yml`, `apps/`, `rootfs/` and `Containerfile`. A host folder SHALL hold only `host.yml`, `rootfs/`, `secrets/` and `age.key.age`, the host's private age key encrypted to the editor keys. Any other direct entry SHALL fail as `<path>: unexpected entry`. stead SHALL ignore entries whose name starts with a dot, and SHALL NOT check the contents of `rootfs/`, `secrets/` or an app's folder.

#### Scenario: Unexpected entry in an image folder
- **WHEN** the repo holds a file `images/web/notes.txt`
- **THEN** stead prints `images/web/notes.txt: unexpected entry` and exits 1

#### Scenario: Dot entries and nested files are ignored
- **WHEN** the repo holds `images/web/.editorconfig`, `images/web/apps/.keep`, `layers/base/rootfs/etc/motd` and `hosts/web1/secrets/app.env.sops`
- **THEN** `stead check` reports nothing for them and exits 0

### Requirement: Apps folder
An app SHALL be a file `apps/<name>.yml` in a layer or image folder, with an optional folder `apps/<name>/` beside it, the source of its `config` volumes. A folder in `apps/` with no file of its name SHALL fail. Any other entry in `apps/` SHALL fail as `<path>: unexpected entry`.

#### Scenario: App folder without its file
- **WHEN** the repo holds `layers/base/apps/orphan/conf.txt` and no `layers/base/apps/orphan.yml`
- **THEN** stead prints `layers/base/apps/orphan: no orphan.yml beside it` and exits 1

#### Scenario: Unexpected entry in apps
- **WHEN** the repo holds a file `images/web/apps/notes.txt`
- **THEN** stead prints `images/web/apps/notes.txt: unexpected entry` and exits 1

### Requirement: Image apps
An image's apps SHALL be the apps of the layers it imports plus its own. An image app SHALL replace a layer app of the same name as a whole.

#### Scenario: Image app replaces a layer app
- **WHEN** layer `base` has app `x` on `host_port: 9000`, image `web` imports `base`, has its own app `x` on `host_port: 9001` and app `y` on `host_port: 9000`
- **THEN** `stead check` exits 0

### Requirement: Layer app clash
Two layers imported by one image SHALL NOT hold an app of the same name, even when the image has its own app of that name. stead SHALL report the clash once per image, at the `imports` line of that image's `image.yml`, naming the image, the two layers and the app.

#### Scenario: Two layers hold the same app
- **WHEN** image `web` imports layers `base` and `extra`, which both hold app `x`, and `web` has its own app `x`
- **THEN** stead prints `images/web/image.yml:5: image web: layers base and extra both hold app x` and exits 1

### Requirement: Layer named twice
A layer SHALL be named at most once in an image's `imports`. A second entry SHALL fail at its own line.

#### Scenario: A layer imported twice
- **WHEN** image `web` has `imports` entries `base` on line 6 and `base` on line 7
- **THEN** stead prints `images/web/image.yml:7: imports: base is named twice` and exits 1

### Requirement: Unique host_port per image
Each `host_port` SHALL be used by at most one of an image's apps, after image apps replace layer apps. stead SHALL report a duplicate once per image, at the `imports` line of that image's `image.yml`, or at line 1 when it has no `imports`, naming the image, the two apps and the port. Two images MAY use the same `host_port`.

#### Scenario: Duplicate host_port across a layer and an image
- **WHEN** layer `base` adds app `cache` on `host_port: 8080`, and image `web`, which imports `base`, has app `site` on `host_port: 8080`
- **THEN** stead prints `images/web/image.yml:5: image web: apps cache and site both use host_port 8080` and exits 1

#### Scenario: Same host_port in two images
- **WHEN** image `web` has app `cache` on `host_port: 9500` and image `db` has app `cache` on `host_port: 9500`
- **THEN** `stead check` exits 0

#### Scenario: Pod host_port collides with another app
- **WHEN** image `db` has no `imports`, its pod app `forum` sets `host_port: 8080` and its app `other` sets `host_port: 8080`
- **THEN** stead prints `images/db/image.yml:1: image db: apps forum and other both use host_port 8080` and exits 1
