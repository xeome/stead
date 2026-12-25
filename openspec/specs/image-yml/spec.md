# image-yml Specification

## Purpose
images/<name>/image.yml defines one shared host image: where it is pushed, its Fedora major, its update time, where apps keep data, the layers it imports, its plugins and the subnet of its shared network.

## Requirements
### Requirement: image.yml keys
`image.yml` SHALL hold `address` (required), `fedora` (required whole number), `update` (optional systemd OnCalendar string), `data_root` (optional), `imports` (optional flat list), `plugins` (optional map of plugin name to settings; stead reads only the `secrets` key of a plugin's settings, as the plugins spec states, and the plugin's templates read the rest), `public` (optional true or false) and `subnet` (optional).

#### Scenario: image.yml without fedora
- **WHEN** `images/db/image.yml` holds only `address: registry.example.com/stead/db`
- **THEN** stead prints `images/db/image.yml:1: fedora: required` and exits 1

#### Scenario: fedora is not a number
- **WHEN** line 2 of `images/web/image.yml` is `fedora: forty`
- **THEN** stead prints `images/web/image.yml:2: fedora: want a whole number, got "forty"` and exits 1

#### Scenario: Plugin settings are not checked
- **WHEN** image `db` sets `plugins: {ntfy: {topic: example, priority: [high, 5]}}`, and `ntfy` is a local plugin
- **THEN** `stead check` exits 0

### Requirement: Update value
When `systemd-analyze` is on PATH, stead SHALL check `update` with `systemd-analyze calendar` and fail with the first line it prints when it rejects the value. When `systemd-analyze` is not on PATH, stead SHALL skip that check, and `stead check` SHALL print `stead: systemd-analyze is not on PATH, not checking update times` to stderr once.

#### Scenario: Update time that is no calendar value
- **WHEN** line 3 of `images/web/image.yml` is `update: "every tuesday at 4"`, and `systemd-analyze` is on PATH
- **THEN** stead prints `images/web/image.yml:3: update: Failed to parse calendar specification 'every tuesday at 4': Invalid argument` and exits 1

#### Scenario: Update times not checked
- **WHEN** line 3 of `images/web/image.yml` is `update: "every tuesday at 4"`, and `systemd-analyze` is not on PATH
- **THEN** `stead check` prints `stead: systemd-analyze is not on PATH, not checking update times` to stderr, nothing to stdout, and exits 0

### Requirement: Update time comes again
When `systemd-analyze` is on PATH, an `update` value that never comes again SHALL fail, because the hosts would never update. So a single date passes until it is over.

#### Scenario: Update time that never comes again
- **WHEN** line 4 of `images/plain/image.yml` is `update: 2020-01-01 04:00`
- **THEN** stead prints `images/plain/image.yml:4: update: 2020-01-01 04:00 never comes again, so the hosts would never update` and exits 1

### Requirement: Address is registry/path
`address` SHALL be a registry host followed by a path, such as `registry.example.com/stead/web`. The registry host is the part before the first `/` and SHALL contain `.` or `:` or be `localhost`.

#### Scenario: Address without a path
- **WHEN** line 1 of `images/web/image.yml` is `address: web`
- **THEN** stead prints `images/web/image.yml:1: address: not registry/path: web` and exits 1

#### Scenario: Address without a registry host
- **WHEN** line 1 of `images/web/image.yml` is `address: user/img`
- **THEN** stead prints `images/web/image.yml:1: address: not registry/path: user/img` and exits 1

### Requirement: data_root is a plain absolute path
`data_root` SHALL be an absolute path in which each slash is followed by at least one letter, digit, `.`, `_` or `-`, with no `.` or `..` segment. So `/` alone and a slash at the end SHALL fail. Without the key, or with an empty value, it SHALL be `/var/lib/stead`.

#### Scenario: Relative data_root
- **WHEN** line 4 of `images/web/image.yml` is `data_root: var/lib/appdata`
- **THEN** stead prints `images/web/image.yml:4: data_root: bad path var/lib/appdata, want an absolute path of letters, digits, ., _ and -, with no . or .. segment and no / at the end` and exits 1

#### Scenario: data_root with a slash at the end
- **WHEN** line 4 of `images/plain/image.yml` is `data_root: /srv/apps/`
- **THEN** stead prints `images/plain/image.yml:4: data_root: bad path /srv/apps/, want an absolute path of letters, digits, ., _ and -, with no . or .. segment and no / at the end` and exits 1

### Requirement: Imports name layers
Each `imports` entry SHALL name a folder under `layers/`.

#### Scenario: Import of a missing layer
- **WHEN** line 6 of `images/web/image.yml` is the `imports` entry `nope` and there is no `layers/nope/`
- **THEN** stead prints `images/web/image.yml:6: imports: no layer named nope` and exits 1

### Requirement: Public is true or false
`public` SHALL be `true` or `false` when set. `public: true` says the registry serves the image without a login.

#### Scenario: public is not true or false
- **WHEN** line 9 of `images/web/image.yml` is `public: maybe`
- **THEN** stead prints `images/web/image.yml:9: public: want true or false, got "maybe"` and exits 1

### Requirement: Subnet in CIDR form
`subnet` SHALL be an IP subnet in CIDR form with no host bits set, such as `10.89.0.0/24`.

#### Scenario: Subnet with host bits set
- **WHEN** line 10 of `images/web/image.yml` is `subnet: 10.89.0.1/24`
- **THEN** stead prints `images/web/image.yml:10: subnet: not a subnet: 10.89.0.1/24` and exits 1
