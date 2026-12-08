# stead-yml Specification

## Purpose
stead.yml at the repo root holds the settings for the whole repo: the stead version it needs, its release branch and the age recipients of its editors.

## Requirements
### Requirement: stead.yml keys
`stead.yml` SHALL hold `version` (required), `release_branch` (optional string) and `editor_keys` (optional list of age recipients). `release_branch` names the branch on origin that `stead push` and `stead install` push from. stead reads it from `stead.yml` at the tip of origin's default branch, the branch origin's HEAD names, never from the checkout. Without it, that branch is the default branch. When origin's HEAD names no branch, they refuse.

#### Scenario: stead.yml without version
- **WHEN** `stead.yml` holds only `release_branch: main`
- **THEN** stead prints `stead.yml:1: version: required` and exits 1

### Requirement: Editor keys are age recipients
Each `editor_keys` entry SHALL be an age recipient: a string that starts with `age1`, plugin recipients such as `age1yubikey1…` included.

#### Scenario: Editor key that is not an age recipient
- **WHEN** the fourth line of `stead.yml` is the `editor_keys` entry `ssh-ed25519 AAAAC3Nza`
- **THEN** stead prints `stead.yml:4: editor_keys: not an age recipient: ssh-ed25519 AAAAC3Nza` and exits 1

#### Scenario: Hardware key accepted
- **WHEN** `editor_keys` lists an X25519 recipient `age1ql3z…` and a hardware recipient `age1yubikey1…`
- **THEN** `stead check` exits 0
