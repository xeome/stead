# host-yml Specification

## Purpose
hosts/<name>/host.yml defines one machine: the image it runs, its hostname, its SSH host key, which its secrets are encrypted to, and whether it is a test host.

## Requirements
### Requirement: host.yml keys
`host.yml` SHALL hold `image` (required), `hostname` (required), `ssh_host_key` (the host's SSH public key: `ssh-ed25519`, the key, and an optional comment) and `test_host` (optional, true or false).

#### Scenario: host.yml without hostname
- **WHEN** `hosts/db1/host.yml` holds only `image: db`
- **THEN** stead prints `hosts/db1/host.yml:1: hostname: required` and exits 1

#### Scenario: test_host is not true or false
- **WHEN** line 3 of `hosts/web1-test/host.yml` is `test_host: maybe`
- **THEN** stead prints `hosts/web1-test/host.yml:3: test_host: want true or false, got "maybe"` and exits 1

#### Scenario: Host ssh_host_key that is not an ssh-ed25519 key
- **WHEN** line 3 of `hosts/web1/host.yml` is `ssh_host_key: hello`
- **THEN** stead prints `hosts/web1/host.yml:3: ssh_host_key: not an ssh-ed25519 public key: hello` and exits 1

### Requirement: hostname is a host name
`hostname` SHALL be one or more labels joined by dots, at most 64 characters in all, because Linux allows no more. A label SHALL hold letters, digits and dashes, with no dash at either end.

#### Scenario: Host name with a space
- **WHEN** line 2 of `hosts/web1/host.yml` is `hostname: web1 example`
- **THEN** stead prints `hosts/web1/host.yml:2: hostname: want labels of letters, digits and dashes, joined by dots, with no dash at either end of a label and at most 64 characters in all, not "web1 example"` and exits 1

### Requirement: Host image exists
`image` SHALL name a folder under `images/`.

#### Scenario: Host names a missing image
- **WHEN** line 1 of `hosts/db1/host.yml` is `image: nope` and there is no `images/nope/`
- **THEN** stead prints `hosts/db1/host.yml:1: image: no image named nope` and exits 1

### Requirement: ssh_host_key with secrets
`ssh_host_key` SHALL be set when the host folder holds `secrets/`.

#### Scenario: Host with secrets and no ssh_host_key
- **WHEN** the folder `hosts/web1/` holds `secrets/` and its `host.yml` has no `ssh_host_key`
- **THEN** stead prints `hosts/web1/host.yml:1: ssh_host_key: required, because the host has secrets/` and exits 1
