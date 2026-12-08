# stead-check Specification

## Purpose
`stead check [dir]` validates a stead repo, by default the current folder, against every format rule, renders its images and hosts, and reports every failure it finds with its file and line.

## Requirements
### Requirement: Report every failure
`stead check` SHALL run every check, print every failure to stdout sorted by file and line, as `<file>:<line>: <message>`, or `<path>: <message>` for a layout failure with no line, and exit 1 when there is any failure and 0 when there is none.

#### Scenario: Valid repo passes
- **WHEN** the user runs `stead check` on a repo with one layer, two images, three hosts and a pod app
- **THEN** stead prints nothing to stdout and exits 0

#### Scenario: Faults in two files
- **WHEN** `stead.yml` has an unknown key `colour` and a bad `editor_keys` entry, and `hosts/db1/host.yml` has no `hostname`
- **THEN** stead prints all three failures, `hosts/db1/host.yml` first, and exits 1

### Requirement: Render failures
`stead check` SHALL also render, offline, every image and host that passed the format checks, and SHALL print each render failure among the others. It SHALL NOT render an image that failed a format check, nor a host of such an image.

#### Scenario: Render failure beside a format failure
- **WHEN** `hosts/db1/host.yml` has no `hostname`, and image `web` imports layers `base` and `extra`, which both hold `rootfs/etc/motd`
- **THEN** stead prints `hosts/db1/host.yml:1: hostname: required` and then `layers/extra/rootfs/etc/motd: image web: layers base and extra both hold this file`, and exits 1

#### Scenario: A broken image is not rendered
- **WHEN** image `web` imports a layer `nope` that does not exist, and layers `base` and `extra`, which both hold `rootfs/etc/motd`
- **THEN** stead prints only `images/web/image.yml:8: imports: no layer named nope` and exits 1

### Requirement: Unknown keys and wrong types
A key that the file's format does not define SHALL fail as `<key>: unknown key`. A value of the wrong type SHALL fail naming the key, the type it wants and the value it got. A wrong value inside a list SHALL name the list's key.

#### Scenario: Unknown key
- **WHEN** line 3 of `hosts/db1/host.yml` is `colour: blue`
- **THEN** stead prints `hosts/db1/host.yml:3: colour: unknown key` and exits 1

#### Scenario: Editor key that is a map
- **WHEN** line 2 of `stead.yml` is `editor_keys: [{a: b}]`
- **THEN** stead prints `stead.yml:2: editor_keys: want a string, got a map` and exits 1

### Requirement: Empty and broken files
An empty YAML file, or one that holds only null, SHALL report each missing required key at line 1. A file that is not valid YAML SHALL fail at the line the YAML parser names.

#### Scenario: Empty host.yml
- **WHEN** `hosts/db1/host.yml` is empty
- **THEN** stead prints `hosts/db1/host.yml:1: image: required` and `hosts/db1/host.yml:1: hostname: required` and exits 1

#### Scenario: Broken YAML
- **WHEN** `hosts/db1/host.yml` holds `image: [db` with no closing bracket
- **THEN** stead prints one failure for `hosts/db1/host.yml` and exits 1

### Requirement: One document per file
A YAML file SHALL hold one document. A second document that holds anything but null SHALL fail at the line of its `---`.

#### Scenario: Second document in host.yml
- **WHEN** line 3 of `hosts/db1/host.yml` is `---` and a second document `image: web` follows it
- **THEN** stead prints `hosts/db1/host.yml:3: more than one document` and exits 1

### Requirement: Version match
`stead.yml` `version` SHALL equal the version of the stead CLI exactly, such as `0.1.0`. A release CLI SHALL fail on a mismatch. A CLI built from a checkout reports its version as `dev`, and SHALL print a warning to stderr and skip the version check.

#### Scenario: Release CLI with the matching version
- **WHEN** stead 9.9.9 runs `stead check` on a repo whose `stead.yml` has `version: 9.9.9`
- **THEN** stead prints nothing and exits 0

#### Scenario: Release CLI with another version
- **WHEN** stead 9.9.9 runs `stead check` on a repo whose `stead.yml` has `version: 0.1.0` on line 1
- **THEN** stead prints `stead.yml:1: version: 0.1.0 does not match stead 9.9.9` and exits 1

#### Scenario: Dev CLI warns
- **WHEN** a dev build of stead runs `stead check` on a valid repo
- **THEN** stead prints a warning to stderr, prints nothing to stdout and exits 0

### Requirement: CLI version
`stead version` SHALL print the CLI's version: the value set at build time when there is one, otherwise the release version without its leading `v` for a `go install` of a release tag, otherwise `dev`.

#### Scenario: Version of a go install of a release
- **WHEN** stead is built by `go install` at tag `v0.1.0`
- **THEN** `stead version` prints `0.1.0`

#### Scenario: Version of a checkout build
- **WHEN** stead is built from a checkout, which records a VCS revision
- **THEN** `stead version` prints `dev`
