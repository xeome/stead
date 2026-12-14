# stead-ci Specification

## Purpose
The stead repo is also a GitHub composite action, `xeome/stead@v<version>`, which a stead repo's workflows call after they check out the repo. It builds the stead CLI from the action's own source, logs in to the one registry that the addresses in `images/*/image.yml` name with the inputs `username` and `password` (by default the workflow's actor and token), and fails when the addresses name more than one registry. With `scan: false`, the default, it runs `stead check`, `stead build` and `stead push`. With `scan: true` it scans the images with grype instead. Scan results stay in the job's log. A scheduled run, and a manual run started on the default branch, works on the tip of the release branch, whichever branch the workflow checked out. The input `test` holds a command that runs on the commit the action builds, before `stead check` and the login. With `scan: true`, the action refuses `test`.

## Requirements
### Requirement: Push after a failed host build
After `stead check` passes, the action SHALL run `stead build` and then `stead push`, even when the build failed, and SHALL fail the job when either failed. A failed `stead check` SHALL fail the job before the build.

#### Scenario: Push after a failed host build
- **WHEN** the build of host `web1` fails and test host `web1-test` of the same image builds
- **THEN** the action pushes `registry.example.com/stead/web:web1-test`, does not push `web1`, and the job fails

### Requirement: Test before the build
With `scan: false` and a non-empty `test`, the action SHALL run `test` as `bash -e -c` in the workspace, after any move to the release tip and before `stead check` and the registry login. The test's environment SHALL hold the registry password as `STEAD_PASSWORD`. A failing test SHALL fail the job with `stead action: test failed: nothing built or pushed`, so nothing is built, logged in or pushed.

#### Scenario: Test runs on the commit the action builds
- **WHEN** `stead.yml` at the tip of `main` has `release_branch: rel`, the tip of `rel` moves every image address to `other.example.com`, a scheduled run starts on a checkout of `main`, and `test` prints `git rev-parse HEAD` and `$STEAD_PASSWORD`
- **THEN** the test prints the commit at the tip of `rel` and the password, and the action pushes `other.example.com/stead/web:web1-test`

### Requirement: Test is not used with scan
With `scan: true` and a non-empty `test`, the action SHALL fail at once with `stead action: test: not used with scan: true`, before any registry login or scan.

#### Scenario: Test with scan
- **WHEN** a run has `scan: true` and `test: "true"`
- **THEN** the action prints `stead action: test: not used with scan: true`, logs in nowhere, scans nothing, and the job fails

### Requirement: Scan fails on a known-exploited match
With `scan: true`, for each image the action SHALL scan the host image of its first host by name and each app image named by an `Image=` line of that image's `/usr/lib/bootc/bound-images.d` files. An image with no hosts SHALL be skipped with one log line. The job SHALL fail when any match is on CISA's known-exploited list, printing the image, the vulnerability and the package, and when any scan fails.

#### Scenario: Scan fails on a known-exploited match
- **WHEN** grype reports CVE-2021-44228, which is known-exploited, in log4j-core 2.14.1 in `registry.example.com/stead/web:web1`
- **THEN** the action prints `registry.example.com/stead/web:web1: known-exploited:` and `CVE-2021-44228 log4j-core 2.14.1`, scans the other images too, and the job fails

### Requirement: Run on the default branch uses the release branch
On a `schedule` event, and on a `workflow_dispatch` event whose branch is the repo's default branch, the action SHALL check out the commit that `stead release-tip` prints, the tip of the release branch on origin, before it reads any file of the repo. So the build, the push and the scan read the images and hosts of the release branch. On any other event, and on a `workflow_dispatch` event on another branch, the action SHALL keep the commit that the run checked out.

#### Scenario: Scheduled scan reads the release branch
- **WHEN** `stead.yml` at the tip of `main` has `release_branch: rel`, the tip of `rel` moves every image address to `other.example.com`, and a scheduled run with `scan: true` starts on a checkout of `main`
- **THEN** the action logs in to `other.example.com` and grype scans the host images at `other.example.com` with the login for `other.example.com`
