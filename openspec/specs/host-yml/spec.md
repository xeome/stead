# host-yml Specification

## Purpose
hosts/<name>/host.yml defines one machine: the image it runs, its hostname, its age public key and whether it is a test host.

## Requirements
### Requirement: host.yml keys
`host.yml` SHALL hold `image` (required), `hostname` (required), `age_key` (the host's age public key, an `age1…` recipient) and `test_host` (optional, true or false).

#### Scenario: host.yml without hostname
- **WHEN** `hosts/db1/host.yml` holds only `image: db`
- **THEN** stead prints `hosts/db1/host.yml:1: hostname: required` and exits 1

#### Scenario: test_host is not true or false
- **WHEN** line 3 of `hosts/web1-test/host.yml` is `test_host: maybe`
- **THEN** stead prints `hosts/web1-test/host.yml:3: test_host: want true or false, got "maybe"` and exits 1

#### Scenario: Host age_key that is not an age recipient
- **WHEN** line 3 of `hosts/web1/host.yml` is `age_key: hello`
- **THEN** stead prints `hosts/web1/host.yml:3: age_key: not an age recipient: hello` and exits 1

### Requirement: Host image exists
`image` SHALL name a folder under `images/`.

#### Scenario: Host names a missing image
- **WHEN** line 1 of `hosts/db1/host.yml` is `image: nope` and there is no `images/nope/`
- **THEN** stead prints `hosts/db1/host.yml:1: image: no image named nope` and exits 1

### Requirement: age_key with secrets
`age_key` SHALL be set when the host folder holds `secrets/`.

#### Scenario: Host with secrets and no age_key
- **WHEN** the folder `hosts/web1/` holds `secrets/` and its `host.yml` has no `age_key`
- **THEN** stead prints `hosts/web1/host.yml:1: age_key: required, because the host has secrets/` and exits 1
