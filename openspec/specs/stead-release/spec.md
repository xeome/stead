# stead-release Specification

## Purpose
Each stead release tag publishes the stead CLI as Linux binaries on its GitHub release, for amd64 and arm64, with a checksum file. The released binary prints the release's version. Releases are not signed and carry no attestations; there are no macOS or Windows builds, packages or container images.

## Requirements
### Requirement: Release binaries
A tag `v<version>` on a commit whose source states `<version>` SHALL publish `stead_<version>_linux_amd64.tar.gz`, `stead_<version>_linux_arm64.tar.gz` and `checksums.txt` on its GitHub release. A tag on a commit whose source states another version SHALL publish nothing.

#### Scenario: Release of a tag that matches the source
- **WHEN** the owner pushes tag `v1.2.3` on a commit whose source states `1.2.3`
- **THEN** the GitHub release `v1.2.3` holds `stead_1.2.3_linux_amd64.tar.gz`, `stead_1.2.3_linux_arm64.tar.gz` and `checksums.txt`, and the binary in each archive prints `1.2.3` on the first line of `stead version`

#### Scenario: Tag that does not match the source
- **WHEN** the owner pushes tag `v0.1.3` on a commit whose source states `0.1.2`
- **THEN** the release run fails and no GitHub release `v0.1.3` exists
