# stead-check Specification

## Purpose
`stead check [--fix] [dir]` validates a stead repo, by default the current folder, against every format rule, renders its images and hosts, and reports every failure it finds with its file and line. It checks each host's secret files by their plaintext sops metadata alone, so it needs no key and runs in CI. With `--fix` it first encrypts each secret file again to the keys the file must have.

## Requirements
### Requirement: Report every failure
`stead check` SHALL run every check, print every failure to stdout sorted by file and line, as `<file>:<line>: <message>`, or `<path>: <message>` for a failure with no line, such as a layout failure or a plugin's `fail` message, which prints as `images/<name>/image.yml: <message>`, and exit 1 when there is any failure and 0 when there is none.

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
`stead.yml` `version` SHALL equal the version of the stead CLI exactly, such as `0.1.0`, and a mismatch SHALL fail. A CLI whose version ends in `-dev`, built between releases, SHALL print a warning to stderr and skip the version check.

#### Scenario: Release CLI with the matching version
- **WHEN** stead 9.9.9 runs `stead check` on a repo whose `stead.yml` has `version: 9.9.9`
- **THEN** stead prints nothing and exits 0

#### Scenario: Release CLI with another version
- **WHEN** stead 9.9.9 runs `stead check` on a repo whose `stead.yml` has `version: 0.1.0` on line 1
- **THEN** stead prints `stead.yml:1: version: 0.1.0 does not match stead 9.9.9` and exits 1

#### Scenario: Dev CLI warns
- **WHEN** stead 0.1.0-dev runs `stead check` on a valid repo whose `stead.yml` has `version: 0.1.0`
- **THEN** stead prints a warning to stderr, prints nothing to stdout and exits 0

### Requirement: CLI version
`stead version` and `stead --version` SHALL print two lines. Line 1 SHALL be the version that the stead source states, such as `0.1.0` at the tag `v0.1.0`, or the value set at build time, the same for every build of a commit. Line 2 SHALL be `revision <revision>, modified <true or false>`, the values of the image labels `stead.cli.revision` and `stead.cli.modified`. A build with no VCS information and no `-dev` suffix SHALL use `v<version>` and `false`.

#### Scenario: Version of a go install of a release
- **WHEN** stead is built by `go install` at tag `v0.1.0`, which records no VCS information, and builds an image
- **THEN** `stead version` prints `0.1.0` and then `revision v0.1.0, modified false`, and the image has the labels `stead.cli.revision="v0.1.0"` and `stead.cli.modified="false"`

#### Scenario: Version of a checkout build
- **WHEN** stead is built from a checkout of commit `3f47e39…` after the last release, whose source states `0.1.0-dev`
- **THEN** line 1 of `stead version` is `0.1.0-dev`, line 2 is `revision 3f47e39…, modified false`, and `stead --version` prints the same two lines

### Requirement: CLI usage
`stead help` SHALL list every command with its arguments and exit 0, and `stead help <command>` SHALL print the usage of that command. `stead <command> -h` SHALL print the same usage to stderr, print nothing to stdout, run no other program, write no file and exit 0.

#### Scenario: Help for one command
- **WHEN** the user runs `stead build -h` in a folder that is not a stead repo
- **THEN** stead prints `usage: stead build [image...]` and the summary of the command to stderr, runs neither git nor podman, and exits 0

### Requirement: Usage errors exit 2
A command given arguments that its usage does not allow SHALL print its usage to stderr and exit 2.

#### Scenario: Install with no host
- **WHEN** the user runs `stead install`
- **THEN** stead prints `usage: stead install [--skip-push] <host>` and the summary of the command to stderr, prints nothing to stdout and exits 2

### Requirement: Flag after the folder
`stead check` and `stead init` SHALL read their flags both before and after the folder argument.

#### Scenario: Fix after the folder
- **WHEN** `stead.yml` lists editor keys A and B, `hosts/web1-test/secrets/site.env.sops` is encrypted to the host key and A, and the holder of A runs `stead check . --fix`
- **THEN** the file is encrypted to the host key, A and B, and stead prints nothing to stdout and exits 0

### Requirement: Errors on stderr
A stead command SHALL print an error that stops it once, to stderr, as `stead: <message>`, and exit 1. Report lines, such as `<file>:<line>: <message>` failures and the notes of `--fix`, SHALL go to stdout.

#### Scenario: Fix without sops
- **WHEN** sops is not on PATH and the user runs `stead check --fix` on a repo whose secret file lacks editor key B
- **THEN** stead prints one line on stderr, `stead: ` and a message that names sops, prints nothing to stdout and exits 1

### Requirement: Warning for every capability
Each command that checks the repo, such as `stead check` or `stead build`, SHALL print to stderr one line for each app or pod member whose `cap_add` holds `ALL`, as `<file>:<line>: warning: <message>`, because its container gets every capability. The warning SHALL NOT change stdout or the exit code. A raw `AddCapability=ALL` line SHALL print no warning.

#### Scenario: App and pod member with every capability
- **WHEN** the user runs `stead check` on a valid repo where line 5 of `images/web/apps/a.yml` is the `cap_add` entry `ALL`, and line 20 of `images/db/apps/forum.yml` sets `cap_add: [ALL]` on the member `db`
- **THEN** stead prints `images/db/apps/forum.yml:20: warning: cap_add: ALL gives the container of app forum's member db every capability` and `images/web/apps/a.yml:5: warning: cap_add: ALL gives the container of app a every capability` to stderr, prints nothing to stdout and exits 0

### Requirement: Secret recipients
Each sops file in `hosts/<host>/secrets/` SHALL be encrypted to exactly the host's `ssh_host_key` and the `editor_keys` of `stead.yml`, read from the file's plaintext sops metadata alone, an SSH key compared without its comment. A missing recipient SHALL fail as `<file>: missing recipient <key>`, an extra one at its line as `<file>:<line>: extra recipient <key>`. The check SHALL run only when the host's `host.yml` and `stead.yml` pass.

#### Scenario: Secret file missing an editor key
- **WHEN** `stead.yml` lists the editor key `age1yubikey1qwt…` and `hosts/web1/secrets/site.env.sops` is not encrypted to it
- **THEN** stead prints `hosts/web1/secrets/site.env.sops: missing recipient age1yubikey1qwt…` and exits 1

#### Scenario: Secret file with an extra recipient
- **WHEN** line 8 of `hosts/web1/secrets/site.env.sops` makes the file encrypted to `age1lggyhq…`, which is neither the host key nor an editor key
- **THEN** stead prints `hosts/web1/secrets/site.env.sops:8: extra recipient age1lggyhq…` and exits 1

### Requirement: Recipients of another kind
A recipient of another kind than age, such as a `sops_pgp__list_0__` stanza, SHALL fail as extra at the stanza's first line as `<file>:<line>: extra recipient of type <kind>`, when the recipient check runs.

#### Scenario: Secret file with a recipient of another kind
- **WHEN** line 8 of `hosts/web1/secrets/site.env.sops` starts a `sops_pgp__list_0__` stanza, and line 10 starts a `sops_kms__list_0__` stanza that holds `sops_kms__list_0__map_context__map_Foo=bar`
- **THEN** stead prints `hosts/web1/secrets/site.env.sops:8: extra recipient of type pgp` and `hosts/web1/secrets/site.env.sops:10: extra recipient of type kms`, and exits 1

### Requirement: Editor keys with secrets
When any host has `secrets/`, `stead.yml` SHALL list at least one `editor_keys` entry, and a missing or empty list SHALL fail as `stead.yml: editor_keys: required, because hosts have secrets/`. Then the recipient check SHALL NOT run. `stead secret edit` SHALL refuse with the same line and exit 1.

#### Scenario: Secret files without editor keys
- **WHEN** `stead.yml` holds only `version: 0.1.0` and host `web1` has `secrets/`
- **THEN** stead prints `stead.yml: editor_keys: required, because hosts have secrets/` and exits 1

### Requirement: Encrypted secret files
Every entry of `secrets/` whose name does not start with a dot SHALL be a file named `<name>.env.sops`, where `<name>` holds lowercase letters, digits and dashes and starts with a letter or digit. Another entry SHALL fail as `<path>: not a secret file: want <name>.env.sops`. A file with no `sops_version` line SHALL fail as `<file>: plaintext: no sops metadata`. stead SHALL run these checks for every host, even one whose `host.yml` fails.

#### Scenario: Plaintext secret file
- **WHEN** `hosts/web1/secrets/app.env.sops` holds only `TOKEN=hunter2`
- **THEN** stead prints `hosts/web1/secrets/app.env.sops: plaintext: no sops metadata` and exits 1

#### Scenario: Plaintext secret beside a host.yml fault
- **WHEN** `hosts/web1/secrets/app.env.sops` holds only `TOKEN=hunter2` and `hosts/web1/host.yml` holds only `image: web`
- **THEN** stead prints the two `host.yml` failures and `hosts/web1/secrets/app.env.sops: plaintext: no sops metadata`, and exits 1

#### Scenario: Secret file with another name
- **WHEN** the repo holds `hosts/web1/secrets/notes.txt`
- **THEN** stead prints `hosts/web1/secrets/notes.txt: not a secret file: want <name>.env.sops` and exits 1

### Requirement: Plaintext values
In a secret file with sops metadata, a value line, one that does not start with `sops_` or `#`, SHALL fail at its line as `<file>:<line>: <key>: plaintext value` when its value is not empty, does not start with `ENC[`, and its key does not end with `_unencrypted`.

#### Scenario: Plaintext value in a sops file
- **WHEN** `hosts/web1/secrets/app.env.sops` sets `sops_unencrypted_suffix=_unencrypted` and holds the lines `EMPTY=`, `X_unencrypted=v` and, at line 4, `PASSWORD=hunter2`
- **THEN** stead prints only `hosts/web1/secrets/app.env.sops:4: PASSWORD: plaintext value` and exits 1

### Requirement: Sops settings made outside stead
The sops metadata of a secret file SHALL hold only `sops_version`, `sops_lastmodified`, `sops_mac`, `sops_unencrypted_suffix=_unencrypted` and recipient lines, those that start with `sops_<kind>__list_<n>__`, because the sops config that stead makes writes no other. Any other `sops_` line SHALL fail at its line as `<file>:<line>: <key>: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv <file>), delete it and run stead secret edit <host> <name>`.

#### Scenario: Plaintext value in a sops file with another selector
- **WHEN** line 9 of `hosts/web1/secrets/app.env.sops` sets `sops_encrypted_regex=^TOKEN$` in place of `sops_unencrypted_suffix`, and line 2 holds `PASSWORD=hunter2`
- **THEN** stead prints `hosts/web1/secrets/app.env.sops:2: PASSWORD: plaintext value` and `hosts/web1/secrets/app.env.sops:9: sops_encrypted_regex: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv hosts/web1/secrets/app.env.sops), delete it and run stead secret edit web1 app`, and exits 1

#### Scenario: Unencrypted suffix set outside stead
- **WHEN** line 9 of `hosts/web1/secrets/app.env.sops` sets `sops_unencrypted_suffix=RD`, and line 2 holds `PASSWORD=hunter2`
- **THEN** stead prints `hosts/web1/secrets/app.env.sops:2: PASSWORD: plaintext value` and `hosts/web1/secrets/app.env.sops:9: sops_unencrypted_suffix: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv hosts/web1/secrets/app.env.sops), delete it and run stead secret edit web1 app`, and exits 1

### Requirement: One file per key name
A key name SHALL appear in at most one secret file of a host. A later file that holds it SHALL fail at its line as `<file>:<line>: <key>: also in <other file>`.

#### Scenario: Key name in two secret files
- **WHEN** `hosts/web1/secrets/app.env.sops` and line 1 of `hosts/web1/secrets/site.env.sops` both hold the key `KEY`
- **THEN** stead prints `hosts/web1/secrets/site.env.sops:1: KEY: also in app.env.sops` and exits 1

### Requirement: App secrets present
For a host that passes its checks, on an image that passes, `hosts/<host>/secrets/` SHALL hold `<name>.env.sops` for each secret that an app of the image lists, pod members included. A missing one SHALL fail as `hosts/<host>/host.yml: secrets/<name>.env.sops: missing, app <app> lists secret <name>`, once per file.

#### Scenario: App secret missing on a host
- **WHEN** app `site` of image `web` lists `secrets: [site]` and host `web1-test` of image `web` has no `secrets/site.env.sops`
- **THEN** stead prints `hosts/web1-test/host.yml: secrets/site.env.sops: missing, app site lists secret site` and exits 1

### Requirement: App secret keys present
For a host that passes its checks, on an image that passes, the key names of `hosts/<host>/secrets/<name>.env.sops` SHALL hold `<KEY>` for each file entry `<name>/<KEY>:<path>` that an app lists, when that file is there. A missing KEY SHALL fail once per pair as `hosts/<host>/host.yml: secrets/<name>.env.sops: <KEY>: missing, app <app> lists secret <name>/<KEY>`.

#### Scenario: App secret KEY missing on a host
- **WHEN** app `site` of image `web` lists `secrets: [site/URL:/run/secrets/url]` and `hosts/web1/secrets/site.env.sops` holds no `URL` key
- **THEN** stead prints `hosts/web1/host.yml: secrets/site.env.sops: URL: missing, app site lists secret site/URL` and exits 1

### Requirement: Registry login present
For a host that passes its checks, on an image that passes and does not set `public: true`, `hosts/<host>/secrets/` SHALL hold `registry.env.sops` with the keys `REGISTRY_USER` and `REGISTRY_TOKEN`, because the secrets unit fails the boot without them. A missing file SHALL fail as `hosts/<host>/host.yml: secrets/registry.env.sops: missing, because image <image> does not set public: true`, and a missing key as `hosts/<host>/host.yml: secrets/registry.env.sops: <key>: missing`.

#### Scenario: Private registry without its login
- **WHEN** image `db` does not set `public: true` and its host `db1` has no `secrets/registry.env.sops`
- **THEN** stead prints `hosts/db1/host.yml: secrets/registry.env.sops: missing, because image db does not set public: true` and exits 1

#### Scenario: Registry login without REGISTRY_TOKEN
- **WHEN** image `db` does not set `public: true` and `hosts/db1/secrets/registry.env.sops` holds no `REGISTRY_TOKEN` key
- **THEN** stead prints `hosts/db1/host.yml: secrets/registry.env.sops: REGISTRY_TOKEN: missing` and exits 1

### Requirement: Fix sops config
`stead check --fix` SHALL run sops with the editor's sops key from the environment and a sops config that stead writes outside the repo for the call, listing the host key and the editor keys. stead SHALL NOT write a `.sops.yaml` into the repo. Then `--fix` SHALL check the repo again and print its failures as `stead check` does.

#### Scenario: Fix adds a new editor key
- **WHEN** `stead.yml` lists editor keys A and B, `hosts/web1-test/secrets/site.env.sops` is encrypted to the host key and A, and the holder of A runs `stead check --fix`
- **THEN** the file is encrypted to the host key, A and B, B decrypts it, and stead prints nothing and exits 0

### Requirement: Fix secret recipients
`stead check --fix` SHALL repair each file that fails the recipient check with one sops call: `sops updatekeys` when the file only lacks recipients, and otherwise `sops rotate`, removing each extra age recipient as the file stores it and adding each missing one. So the data key changes in the write that drops a recipient, and a failed call leaves the file failing the check.

#### Scenario: Fix after an editor key is removed
- **WHEN** `stead.yml` lists only editor key B, `hosts/web1-test/secrets/site.env.sops` is encrypted to the host key, A and B, and the holder of B runs `stead check --fix`
- **THEN** the file is encrypted to the host key and B under a new data key, A's old stanza does not open it, and stead prints `hosts/web1-test/secrets/site.env.sops: change its values: a removed editor key could read them` and exits 0

### Requirement: Fix asks to change values
When `stead check --fix` removes an `age1` editor key from a file, it SHALL print `<file>: change its values: a removed editor key could read them`, because the file's old version in git opens with that key. A removed host key SHALL ask for nothing.

#### Scenario: Fix after a host key swap
- **WHEN** `ssh_host_key` of host `web1-test` is a new key, its secret file is encrypted to the old host key and editor key A, and the holder of A runs `stead check --fix`
- **THEN** the file is encrypted to the new host key and A under a new data key, the old host key does not open it, and stead prints nothing and exits 0

### Requirement: Fix failures
When sops fails on a file, `stead check --fix` SHALL print `<file>: sops failed (<error>); an editor whose key the file lists must run stead check --fix` and then sops' output, go on with the next file and exit 1. A missing sops SHALL fail with one line that names it.

#### Scenario: Fix with a key that opens no file
- **WHEN** `stead.yml` adds editor key C, `hosts/web1-test/secrets/site.env.sops` is not encrypted to C, and the holder of C runs `stead check --fix`
- **THEN** stead prints `hosts/web1-test/secrets/site.env.sops: sops failed (exit status 128); an editor whose key the file lists must run stead check --fix` and exits 1
