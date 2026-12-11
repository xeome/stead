# stead-push Specification

## Purpose
`stead push [image [host...]]` pushes the host images that `stead build` made to their registry, and only those whose stead folder is the same as at the tip of the release branch on origin. With no argument it pushes every host of the repo in the current folder, with an image name the hosts of that image, and with host names after it only those hosts. Pushing the shared image is not part of it.

## Requirements
### Requirement: Push only images that match the release tip
`stead push` SHALL read the release tip once from `refs/stead/release`, set by `git fetch origin -- +refs/heads/<release branch>:refs/stead/release`. Unless the host is a test host, it SHALL push an image only when `git diff --quiet <revision label> <tip> -- .` in the stead folder exits 0. On exit 1 the reason SHALL be `the stead folder differs from the tip of <branch>`; otherwise `the label commit <revision> is not in this repo; fetch it, or build again from the tip`.

#### Scenario: Image built from the tip is pushed
- **WHEN** the image `registry.example.com/stead/web:web1` has the revision label of the tip of `main` on origin, and the user runs `stead push web web1`
- **THEN** stead runs `podman push --digestfile <file> <image ID> registry.example.com/stead/web:web1`, prints `web1 sha256:…` with the digest from that file and exits 0

#### Scenario: Image built before the tip moved is refused
- **WHEN** the image of host `web1` has the revision label of commit `a1`, and another clone has since pushed commit `b2`, which adds `notes.txt` to the stead folder, to `main` on origin
- **THEN** stead does not push it, prints `stead: web1: not pushed: the stead folder differs from the tip of main` and exits 1

#### Scenario: Image built before a change outside the stead folder is pushed
- **WHEN** the stead repo is the folder `deploy` of the git repo, the image of host `web1` has the revision label of commit `a1`, and commit `b2` on `main` on origin adds only `README.md` at the top of the git repo
- **THEN** `stead push web web1` pushes it, prints `web1 sha256:…` and exits 0

### Requirement: Release branch
The release branch SHALL be `release_branch` of `stead.yml` at the tip of the default branch, the branch origin's HEAD names, fetched as `refs/stead/default`. Without it, it SHALL be the default branch. The checkout's `stead.yml` SHALL NOT choose it. When origin's HEAD names no branch, `stead push` and `stead install` SHALL push nothing, print one line that says to point origin's HEAD at the release branch, and exit 1.

#### Scenario: Release branch from origin's HEAD
- **WHEN** `stead.yml` has no `release_branch`, HEAD of origin points to `rel`, the tip of `rel` adds `notes.txt` to the stead folder of `main`, the image of host `db1` was built from the tip of `rel`, and the image of host `web1` from the tip of `main`
- **THEN** `stead push` pushes the image of `db1`, names `web1` as not pushed and exits 1

#### Scenario: Release branch other than the default
- **WHEN** `stead.yml` at the tip of `main` has `release_branch: rel`, the default branch of origin is `main`, the tip of `rel` adds `notes.txt` to the stead folder of `main`, the image of host `db1` was built from the tip of `rel`, and the image of host `web1` from the tip of `main`
- **THEN** `stead push` pushes the image of `db1`, names `web1` as not pushed and exits 1

#### Scenario: Origin names no default branch
- **WHEN** HEAD of origin points to a branch that does not exist, and the checkout's `stead.yml` has `release_branch: main`
- **THEN** `stead push` pushes nothing, prints `stead: origin's HEAD names no branch; point it at the release branch (for a bare repo, git symbolic-ref HEAD refs/heads/<branch>; on a forge, its default-branch setting)` and exits 1

#### Scenario: Branch that names itself the release branch
- **WHEN** a commit on branch `topic` sets `release_branch: topic`, `topic` is pushed to origin, and the image of `web1` was built from that commit
- **THEN** `stead push web web1` does not push it, names `web1` on stderr and exits 1

#### Scenario: Tag named like the release branch
- **WHEN** `stead.yml` has `release_branch: rel`, origin has the branch `rel`, whose tip adds `notes.txt`, and a tag `rel` on the commit before it, and the image of `db1` was built from the tip of the branch `rel`
- **THEN** `stead push db` pushes it and exits 0

#### Scenario: Tag named like the default branch
- **WHEN** origin has a tag `main` on the tip of branch `topic`, where `stead.yml` sets `release_branch: topic`, and the image of `web1` was built from that commit
- **THEN** `stead push` reads `stead.yml` from the branch `main`, does not push the image of `web1`, and names `web1` on stderr

### Requirement: Test hosts push from any commit
A host whose `host.yml` at the tip of the release branch sets `test_host: true` SHALL be a test host. stead SHALL push the image of a test host from any commit. A `test_host: true` that only a branch other than the release branch sets SHALL NOT make a host a test host.

#### Scenario: Test host pushes from a branch commit
- **WHEN** `hosts/web1-test/host.yml` sets `test_host: true` at the tip, and the image of `web1-test` was built from a commit on branch `topic`
- **THEN** `stead push web web1-test` pushes it and prints `web1-test sha256:…`

#### Scenario: test_host set only on a branch
- **WHEN** a commit on branch `topic` adds `test_host: true` to `hosts/web1/host.yml`, and the image of `web1` was built from that commit
- **THEN** `stead push web web1` does not push it, names `web1` on stderr and exits 1

### Requirement: Image without a revision is refused
stead SHALL push no image that has no `org.opencontainers.image.revision` label, test hosts included, because `stead build` leaves the label out when it builds a git tree with changes.

#### Scenario: Test host image with no revision label
- **WHEN** the image of test host `web1-test` has no revision label
- **THEN** `stead push web web1-test` does not push it, names `web1-test` on stderr and exits 1

### Requirement: Image built by a changed CLI
stead SHALL NOT push the image of a host that is not a test host unless the image's `stead.cli.modified` label is exactly `false`. A missing label is refused. The reason it prints SHALL name both causes: uncommitted changes or untracked files in the stead checkout the CLI was built from. The image of a test host SHALL still be pushed.

#### Scenario: CLI built from a changed checkout
- **WHEN** the images of `web1` and test host `web1-test` were built from the tip by a stead CLI labelled `stead.cli.modified="true"`
- **THEN** `stead push web` pushes the image of `web1-test`, prints a line for `web1` that names uncommitted changes and untracked files, and exits 1

#### Scenario: Image without the stead.cli.modified label
- **WHEN** the image of `web1` was built from the tip and has no `stead.cli.modified` label
- **THEN** `stead push web web1` does not push it, names `web1` on stderr and exits 1

### Requirement: Push report
For each host it pushes, stead SHALL print one line `<host> <digest>` on stdout. For each host it does not push, because the host has no image, a rule refuses the image or `podman push` fails, it SHALL print `stead: <host>: not pushed: <reason>` on stderr and go on with the other hosts. It SHALL exit 1 when any host was not pushed. `stead push <image>` for an image with no hosts SHALL print that the image has no hosts and exit 1.

#### Scenario: Image with no hosts
- **WHEN** image `db` has no hosts
- **THEN** `stead push db` prints a line saying `db` has no hosts and exits 1

#### Scenario: Host with no image
- **WHEN** `registry.example.com/stead/web:web1` does not exist, and the image of `web1-test` was built from the tip
- **THEN** `stead push web` prints `stead: web1: not pushed: …`, pushes the image of `web1-test`, prints `web1-test sha256:…` and exits 1

### Requirement: Release tip
`stead release-tip` SHALL print the commit that `stead push` compares images against, the tip of the release branch on origin read as `stead push` reads it, and exit 0.

#### Scenario: Release tip of a release branch
- **WHEN** `stead.yml` at the tip of `main` has `release_branch: rel`, the tip of `rel` on origin is commit `b2`, and the checkout is on `main`
- **THEN** `stead release-tip` prints `b2` and exits 0
