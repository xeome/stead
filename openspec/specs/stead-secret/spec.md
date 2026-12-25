# stead-secret Specification

## Purpose
`stead secret edit <host> <name>` edits one secret file of a host in sops, encrypted to the host's SSH key and the editor keys, with no `.sops.yaml` in the repo.

## Requirements
### Requirement: Edit a secret
`stead secret edit <host> <name>`, run at the repo root, SHALL open `hosts/<host>/secrets/<name>.env.sops` in sops' editor, with a sops config that stead makes for the call outside the repo, listing the host's `ssh_host_key` and every `editor_keys` entry of `stead.yml`. When the file does not exist, stead SHALL create it, and `secrets/`, as a dotenv sops file encrypted to those keys. stead SHALL NOT write a `.sops.yaml` into the repo.

#### Scenario: Edit a new secret
- **WHEN** host `web1-test` has no `secrets/` and the user runs `stead secret edit web1-test site` and writes `KEY=one` in the editor
- **THEN** `hosts/web1-test/secrets/site.env.sops` is a dotenv sops file encrypted to the host key and the editor keys, and `stead check` exits 0

### Requirement: Edit without a change
When the editor is closed without a change, `stead secret edit` SHALL exit 0 and leave the file as it was. It SHALL NOT create a file for a new secret then.

#### Scenario: Editor closed without a change
- **WHEN** the user runs `stead secret edit web1-test site` and closes the editor without a change
- **THEN** stead exits 0, and `hosts/web1-test/secrets/site.env.sops` keeps every byte

### Requirement: Note on an unused secret
When `stead secret edit <host> <name>` has created a secret that no app and no active plugin of the host's image lists, and that is not `registry`, it SHALL print `<file>: no app or plugin of <host> uses it yet` and exit 0, because a mistake in the name makes a new file. It SHALL print no note when the host's image fails a format check of `stead check`. A render failure alone, such as a `rootfs/` file at the path of a generated file, does not stop the note.

#### Scenario: New secret that no app lists
- **WHEN** the user runs `stead secret edit web1-test sit`, writes `KEY=one` in the editor, and no app or plugin lists `sit`
- **THEN** stead creates the file, prints `hosts/web1-test/secrets/sit.env.sops: no app or plugin of web1-test uses it yet` and exits 0

### Requirement: Host key and name required
`stead secret edit` SHALL fail with exit 1, and create nothing, when the host's `host.yml` has no valid `ssh_host_key`, or when `<name>` is not lowercase letters, digits and dashes starting with a letter or digit.

#### Scenario: Edit on a host without a host key
- **WHEN** `hosts/web1-test/host.yml` has no `ssh_host_key` and the user runs `stead secret edit web1-test site`
- **THEN** stead exits 1 and `hosts/web1-test/secrets/` does not exist

#### Scenario: Edit a secret with a bad name
- **WHEN** the user runs `stead secret edit web1-test ../site`
- **THEN** stead exits 1 and `hosts/web1-test/secrets/` does not exist

### Requirement: Edit refuses other recipients
When `hosts/<host>/secrets/<name>.env.sops` exists and fails the recipient check of `stead check`, `stead secret edit <host> <name>` SHALL print `<file>: recipients differ from stead.yml and host.yml; run stead check --fix first`, exit 1 and not open the file, because sops edit keeps the file's own recipients and data key.

#### Scenario: Edit a secret whose recipients differ
- **WHEN** `stead.yml` lists only editor key B, `hosts/web1-test/secrets/site.env.sops` is encrypted to the host key, A and B, and the holder of B runs `stead secret edit web1-test site`
- **THEN** stead prints `hosts/web1-test/secrets/site.env.sops: recipients differ from stead.yml and host.yml; run stead check --fix first`, exits 1 and leaves the file as it was

### Requirement: Edit refuses a failing config
When `stead.yml` or `hosts/<host>/host.yml` fails a check, `stead secret edit <host> <name>` SHALL print those failures as `stead check` does, exit 1 and not open the file, because the recipient check does not run then.

#### Scenario: Edit with a removed editor and an unknown key in host.yml
- **WHEN** `stead.yml` lists only editor key B, `hosts/web1-test/secrets/site.env.sops` is encrypted to the host key, A and B, line 4 of `hosts/web1-test/host.yml` sets `bogus: 1`, and the holder of B runs `stead secret edit web1-test site`
- **THEN** stead prints `hosts/web1-test/host.yml:4: bogus: unknown key`, exits 1 and leaves the file as it was

### Requirement: Edit refuses settings made outside stead
When `hosts/<host>/secrets/<name>.env.sops` holds a sops metadata line that `stead check` fails as set outside stead, `stead secret edit <host> <name>` SHALL print that failure as `stead check` does, exit 1 and not open the file, because sops edit keeps the setting, so new values could stay plain.

#### Scenario: Edit a secret with a selector set outside stead
- **WHEN** line 7 of `hosts/web1-test/secrets/site.env.sops` sets `sops_encrypted_regex=^KEY$` and the user runs `stead secret edit web1-test site`
- **THEN** stead prints `hosts/web1-test/secrets/site.env.sops:7: sops_encrypted_regex: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv hosts/web1-test/secrets/site.env.sops), delete it and run stead secret edit web1-test site`, exits 1 and leaves the file as it was
