# stead-ci Specification

## Purpose
The stead repo is also a GitHub composite action, `xeome/stead@v<version>`, which a stead repo's workflows call after a checkout. It builds the stead CLI from the action's own source, logs in to the one registry that the addresses in `images/*/image.yml` name with the inputs `username` and `password` (by default the workflow's actor and token), and fails when the addresses name more than one registry. With `scan: false`, the default, it runs `stead check`, `stead build` and `stead push`. With `scan: true` it scans the images with grype instead. Scan results stay in the job's log.

## Requirements
### Requirement: Push after a failed host build
After `stead check` passes, the action SHALL run `stead build` and then `stead push`, even when the build failed, and SHALL fail the job when either failed. A failed `stead check` SHALL fail the job before the build.

#### Scenario: Push after a failed host build
- **WHEN** the build of host `web1` fails and test host `web1-test` of the same image builds
- **THEN** the action pushes `registry.example.com/stead/web:web1-test`, does not push `web1`, and the job fails

### Requirement: Scan fails on a known-exploited match
With `scan: true`, for each image the action SHALL scan the host image of its first host by name and each app image named by an `Image=` line of that image's `/usr/lib/bootc/bound-images.d` files. An image with no hosts SHALL be skipped with one log line. The job SHALL fail when any match is on CISA's known-exploited list, printing the image, the vulnerability and the package, and when any scan fails.

#### Scenario: Scan fails on a known-exploited match
- **WHEN** grype reports CVE-2021-44228, which is known-exploited, in log4j-core 2.14.1 in `registry.example.com/stead/web:web1`
- **THEN** the action prints `registry.example.com/stead/web:web1: known-exploited:` and `CVE-2021-44228 log4j-core 2.14.1`, scans the other images too, and the job fails
