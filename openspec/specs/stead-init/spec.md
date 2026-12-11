# stead-init Specification

## Purpose
`stead init [--no-ci] [dir]` starts a stead repo in `dir`, by default the current folder. It writes `stead.yml` with the user's sops age key as the editor key, making the key when the user has none, and, unless `--no-ci`, the GitHub workflows `.github/workflows/build.yml` and `.github/workflows/scan.yml`, which call the stead action. It writes no other file or folder in the repo.

## Requirements
### Requirement: Init writes stead.yml
`stead init` SHALL write `stead.yml` with `version`, the CLI's version without a `-dev` suffix, and `editor_keys`, the recipients of the user's age key. Unless `--no-ci` is given, it SHALL also write `.github/workflows/build.yml`, which builds and pushes weekly, and `.github/workflows/scan.yml`, which scans daily, each calling `xeome/stead@v<version>`. When the CLI's version ends in `-dev`, init SHALL print that the workflows fail until that release exists.

#### Scenario: Init writes stead.yml
- **WHEN** stead 0.1.0-dev runs `stead init` in an empty folder
- **THEN** stead writes `stead.yml` with `version: 0.1.0` and the user's recipient in `editor_keys`, writes `build.yml` and `scan.yml` that use `xeome/stead@v0.1.0`, `scan.yml` with `scan: true`, and `stead check` passes on the folder

### Requirement: Init uses an existing key
The age key file SHALL be `$SOPS_AGE_KEY_FILE`, or else `sops/age/keys.txt` in the user's config folder, where sops looks for it. When the file exists, `editor_keys` SHALL hold every recipient that `age-keygen -y <file>` prints, and init SHALL NOT change the file. When `age-keygen -y` fails, init SHALL print `<file>: age-keygen -y failed; add your recipient to stead.yml editor_keys by hand`, write nothing and exit 1.

#### Scenario: Init uses an existing key
- **WHEN** `SOPS_AGE_KEY_FILE` names a file that holds two age identities, and the user runs `stead init`
- **THEN** `editor_keys` in `stead.yml` holds both their recipients, and the key file is unchanged

### Requirement: Init makes a key
When the age key file does not exist, init SHALL make its folder with mode 0700 and the key with `age-keygen -o <file>`, which writes it with mode 0600, and SHALL print that editing secrets needs sops 3.12 or newer, because age-keygen makes a post-quantum key. Without `age-keygen` on PATH, init SHALL print `install age, or put your age key at <file>` and exit 1.

#### Scenario: Init makes a key
- **WHEN** the user has no `~/.config/sops/age/keys.txt` and runs `stead init`
- **THEN** stead makes that file with mode 0600 in a folder with mode 0700, puts its recipient in `editor_keys`, and prints that editing secrets needs sops 3.12 or newer

### Requirement: Init without CI
`stead init --no-ci` SHALL write only `stead.yml`.

#### Scenario: Init without CI
- **WHEN** the user runs `stead init --no-ci` in an empty folder
- **THEN** the folder holds only `stead.yml`, and no `.github` folder

### Requirement: Init refuses an existing repo
Before it reads or makes a key, init SHALL check each file it would write, print `stead: <path> exists` for each one that exists, and exit 1 without writing anything when any does.

#### Scenario: Init refuses an existing repo
- **WHEN** the folder holds `stead.yml` and `.github/workflows/scan.yml`, and the user runs `stead init`
- **THEN** stead names both files, makes no key, writes no `build.yml` and exits 1

### Requirement: Init says what it wrote
After it writes the repo, `stead init` SHALL print `wrote <path>` for each file it wrote, and last `next: add images/<name>/image.yml and hosts/<name>/host.yml, then run stead check`. The line that says the workflows fail until the release exists SHALL go to stderr.

#### Scenario: Init prints its files and the next step
- **WHEN** stead 0.1.0-dev runs `stead init repo` on the empty folder `repo`
- **THEN** stdout holds `wrote repo/stead.yml`, `wrote repo/.github/workflows/build.yml` and `wrote repo/.github/workflows/scan.yml`, and ends with `next: add images/<name>/image.yml and hosts/<name>/host.yml, then run stead check`, stderr says that the workflows fail until stead 0.1.0 exists, and stead exits 0
