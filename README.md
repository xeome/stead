# stead

stead builds bootable host images from a git repo of YAML files. Each image is a Fedora bootc system that runs your apps as Podman Quadlets, with their secrets encrypted to each host's SSH key by sops. `stead check` validates the repo, `stead build` builds one shared image per image and one thin image per host with podman, and `stead push` pushes them, refusing an image whose stead folder differs from the tip of the release branch on origin, except for a test host. Each host updates itself from the registry on a schedule. The same CLI runs as a GitHub action, `uses: xeome/stead@v<version>`, which builds and pushes on a schedule and scans the images for known-exploited vulnerabilities.

## Quickstart

1. Install git, age, podman 5.1 or newer and skopeo on the build machine. [Requirements](#requirements) lists what each one is for.
2. Install stead: download `stead_<version>_linux_amd64.tar.gz` or `stead_<version>_linux_arm64.tar.gz` from a GitHub release, or run `go install github.com/xeome/stead/cmd/stead@v<version>`.
3. Start the repo. `stead init` writes `stead.yml` with your age key as the editor key, making the key when you have none, and the workflows `.github/workflows/build.yml` and `.github/workflows/scan.yml`:

```text
git init infra && cd infra
stead init
```

4. Add one image. `public: true` says the registry serves the image without a login, so the host needs no registry secret. stead does not change the registry: make the registry repository allow pulls without a login, because some registries, such as ghcr.io, make a newly pushed package private. Or drop `public: true` and, after step 6 adds web1, add the registry secret with `stead secret edit web1 registry`, which needs sops; the file must hold `REGISTRY_USER` and `REGISTRY_TOKEN`. `update` is when the host updates: each update reboots the host into the new image at that time:

```yaml
# images/web/image.yml
address: registry.example.com/stead/web
fedora: 44
public: true
update: Sun 04:00
```

5. Add one app to the image. An app's `host_port` binds 127.0.0.1 only, while `publish:` binds the address it names, such as `0.0.0.0:443:8443`. An app with `network: host` publishes nothing: its `host_port` is the port the app itself listens on, on the addresses it binds:

```yaml
# images/web/apps/web.yml
image: registry.example.com/web:1
port: 80
host_port: 8080
memory: 256M
```

6. Add one host. `ssh_host_key` is the SSH host key of the machine that becomes the host; `ssh-keyscan -t ed25519 <machine> 2>/dev/null | grep -v '^#' | cut -d' ' -f2-` prints it:

```yaml
# hosts/web1/host.yml
image: web
hostname: web1.example.com
ssh_host_key: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOF85hyu/XRV//HL7LRji1wEWTgC8uDU0xhYe7N7IjEX root@web1
```

7. Check the repo, commit it and push the commit to origin. stead push compares each image with the tip of the release branch on origin, which is the branch origin's HEAD names unless `stead.yml` sets `release_branch`:

```text
stead check
git add -A && git commit -m "Add web1"
git remote add origin git@example.com:you/infra.git
git push -u origin HEAD
```

8. Log in to the registry, then install the host. `stead install` builds and pushes the image of `web1`, then prints the steps to run as root on the machine:

```text
podman login registry.example.com
stead install web1
```

## Files

| File | Spec |
| --- | --- |
| `stead.yml` | [stead-yml](openspec/specs/stead-yml/spec.md) |
| `images/<image>/image.yml` | [image-yml](openspec/specs/image-yml/spec.md) |
| `images/<image>/apps/<app>.yml`, `layers/<layer>/apps/<app>.yml` | [app-format](openspec/specs/app-format/spec.md) |
| `hosts/<host>/host.yml` | [host-yml](openspec/specs/host-yml/spec.md) |
| `hosts/<host>/secrets/<name>.env.sops` | [stead-secret](openspec/specs/stead-secret/spec.md) |
| `plugins/<plugin>/` and `plugins:` in `image.yml` | [plugins](openspec/specs/plugins/spec.md), [caddy](openspec/specs/caddy/spec.md) |
| `layers/`, `rootfs/` and the repo tree | [repo-layout](openspec/specs/repo-layout/spec.md), [image-content](openspec/specs/image-content/spec.md) |
| `.github/workflows/build.yml`, `.github/workflows/scan.yml` | [stead-init](openspec/specs/stead-init/spec.md), [stead-ci](openspec/specs/stead-ci/spec.md) |

## Requirements

| Need | When | Enforced by |
| --- | --- | --- |
| podman 5.1.0 or newer | `stead build`, `stead push` and `stead install`, on the build machine; `podman login` to the registry | `cmd/stead/build.go` `buildImages`, the podman version check; `cmd/stead/push.go` `pushHost` runs `podman image inspect` and `podman push` |
| skopeo | `stead build` and `stead install`, which pin the app images with it | `cmd/stead/build.go` `buildImages` |
| systemd-analyze | `stead check` of an image that sets `update`; without it, check skips the update-time check and prints a warning to stderr | `internal/repo/files.go` `imageFile`; `cmd/stead/main.go` `check` warns |
| age (`age-keygen`) | `stead init`, even for a repo with no secrets | `cmd/stead/init.go` `editorKeys` |
| A clean git tree | `stead build`; a dirty tree builds images with no revision label, which `stead push` refuses | `cmd/stead/build.go` `source` warns; `cmd/stead/push.go` `pushHost` refuses |
| sops | Any secret that an app, a plugin or Caddy lists, and the registry login of a host whose image does not set `public: true` | `internal/repo/secrets.go` `hostSecrets` requires the files; `internal/secrets/secrets.go` `run` runs sops |
| sops 3.12 or newer | Editing secrets with an age key that age-keygen 1.4 made; `stead init` prints this note, and nothing checks it | `cmd/stead/init.go` `initRepo` |
| origin's HEAD names a branch | `stead push`, `stead install` and `stead release-tip` | `cmd/stead/push.go` `releaseTip` |
| A Linux machine with podman and an SSH key for root, that does not already run bootc; such a host moves with `bootc switch` | The machine that `stead install` puts a host on | [stead-install](openspec/specs/stead-install/spec.md) |
| `permissions: packages: write` | `build.yml` | `cmd/stead/init.go` `buildYml` |
| `permissions: packages: read` | `scan.yml` | `cmd/stead/init.go` `scanYml` |
| One registry across every image `address` | The action, which logs in to one registry | `scripts/action.sh` `login` |

## The action

`stead init` writes two workflows that call the action: `build.yml` checks, builds and pushes every host; `scan.yml` sets `scan: true`.

| Input | Default | Use |
| --- | --- | --- |
| `scan` | `false` | Scan each image through its first host by name, and the app images that host image binds, for known-exploited vulnerabilities, in place of the build and push. |
| `test` | `""` | A bash command, run as `bash -e -c` in the workspace on the commit the action builds, before `stead check`. When it fails, nothing is built or pushed. Its environment holds the registry password as `STEAD_PASSWORD`. Not used with `scan: true`. |
| `username` | `${{ github.actor }}` | The registry username. |
| `password` | `${{ github.token }}` | The registry password or token. |

`build.yml` needs `packages: write` and `scan.yml` needs `packages: read`, as the [Requirements](#requirements) state. A scheduled run, and a manual run started on the default branch, check out the tip of the release branch on origin before they read any file, so they build and scan the release branch ([stead-ci](openspec/specs/stead-ci/spec.md), "Run on the default branch uses the release branch").

## Upgrading

Change `version` in `stead.yml` and both `uses: xeome/stead@v<version>` lines in one commit: `stead check` fails when `stead.yml` does not name the CLI's version ([stead-check](openspec/specs/stead-check/spec.md), "Version match"). In 0.x, a minor release can break the repo format, and an old key gets no alias. The release notes list the commit subjects since the last release, so read them for renamed keys before you upgrade.

## What push refuses

`stead push` first runs `stead check`, then reads the release branch on origin, then checks each host image (`cmd/stead/push.go`). It exits 1 on any refusal.

These errors stop the whole push before any host is checked. stead prints each one as `stead: <error>`:

- The repo fails `stead check`. Fix what it prints.
- `git ls-remote --symref origin HEAD: exit status 128`: the repo has no origin, or git cannot reach origin or log in to it. Run `git ls-remote origin` to see git's error.
- `origin's HEAD names no branch`: point origin's HEAD at the release branch, as the message says.
- `git fetch origin <branch>: ...`: git cannot fetch origin's HEAD branch, or the release branch that `stead.yml` names at the tip of origin's HEAD branch. git prints its error above the line. A release branch missing on origin is the usual cause: push it.
- `stead.yml at the tip of <branch> on origin: ...`: `stead.yml` at the tip of origin's HEAD branch is not valid YAML, or its `release_branch` is not a string. Fix it on that branch and push it.
- `git rev-parse <ref>: ...`: the fetched tip, `refs/stead/default` or `refs/stead/release`, names no commit. Run `git rev-parse --verify <ref>^{commit}` to see git's error.

These refusals stop one host, and push goes on with the next. stead prints each one as `stead: <host>: not pushed: <reason>`:

- `no image <address>:<host>: stead build makes it`: run `stead build`.
- `podman image inspect <tag>: want one image, got ...`: podman returned output stead cannot read as one image. Run `podman image inspect <tag>` to see it.
- `the image has no revision label`: it was built from a git tree with changes. Commit them and run `stead build` again. This applies to every host, test hosts too.
- `the image has no stead.cli.modified="false" label`, or `the stead CLI that built it was built from a checkout with uncommitted changes or untracked files`: the CLI counts as modified when it was built from a checkout with changes, or is a `-dev` build that carries no git info, such as the action pinned by SHA or `go install` at a commit (`cmd/stead/main.go` `cliRevision`). Use a CLI built from a clean checkout or from a release tag, and build again.
- `the label commit <commit> is not in this repo`: fetch that commit, or build again from the tip.
- `the stead folder differs from the tip of <branch>`: the image was built from a commit whose stead folder is not the release tip. Push the commit to the release branch, or check out the tip, and build again.
- `podman push: ...`: run `podman login` to the registry.

A test host, one whose `host.yml` at the tip of the release branch on origin sets `test_host: true`, skips every check after the revision label.

`stead install <host>` reads the release branch on origin as push does. Before it builds, it refuses a host that is not a test host when the stead folder at HEAD differs from the tip, and prints `stead: <host>: not installed: <reason>`. After the build it pushes as `stead push` does, with the same `not pushed:` reasons.

## Usage

```text
$ stead help
usage: stead <command> [arguments]

  stead init [--no-ci] [dir]       Start a stead repo in dir, by default the current folder: stead.yml and, unless --no-ci, the GitHub workflows build.yml and scan.yml.
  stead check [--fix] [dir]        Check the stead repo in dir, by default the current folder. --fix first encrypts each secret file to the host key and the editor keys.
  stead build [image...]           Build the shared image and the host images of each image, by default of every image.
  stead push [image [host...]]     Push the host images that match the tip of the release branch, by default of every host.
  stead install <host>             Build and push the image of host, then print the steps that install it on a machine.
  stead secret edit <host> <name>  Edit hosts/<host>/secrets/<name>.env.sops with sops.
  stead version                    Print the version, then the revision the CLI was built from.
  stead release-tip                Print the commit of the release branch on origin that stead push compares images against.
  stead help [command]             Print the commands, or the usage of one command.

exit codes: 0 ok, 1 failure, 2 usage
```
