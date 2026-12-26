# Releasing stead

In the commands, `X.Y.Z` is the new version and `X.Y.N` is the one after it, such as 0.2.6 and 0.2.7. Start in a clone of this repo in a folder named `stead`, with `main` checked out and no uncommitted changes.

## 1. Make and push the release commit

Use a worktree on its own branch, so that `main` stays untouched until the tests pass. Push that branch at once, so that GitHub's tests run while you do step 2: a fault that shows only on GitHub would otherwise be found after the tag is public.

```sh
git pull --ff-only &&
  git worktree add -b release-vX.Y.Z ../stead-vX.Y.Z main &&
  cd ../stead-vX.Y.Z &&
  sed -i 's/^var version = .*/var version = "X.Y.Z"/' cmd/stead/main.go &&
  go test ./... && git commit -m "Release vX.Y.Z" cmd/stead/main.go &&
  git push origin release-vX.Y.Z
```

If the tests fail, nothing is committed or pushed. Run `git restore cmd/stead/main.go` in the worktree to take the version change back, then clean up and start again as in step 2.

## 2. Run the VM tests and check GitHub's

CI never boots an image, so run these three scripts by hand, in the worktree:

- `scripts/vm-smoke.sh` proves that `stead vm run` boots test hosts, that a host updates, and that a host whose boot check always fails stops after four boots. It needs `/dev/kvm`, about 8 GB of free memory and about 30 minutes.
- `scripts/install-vm.sh` proves that the steps `stead install` prints turn a stock Fedora machine into a host, and that this host updates, rolls back a bad image and doesn't apply it again. It needs `/dev/kvm`, about 4 GB of free memory, about 20 minutes, several GB in the temporary folder, and an address of this machine that a VM can reach. The default is Docker's `172.17.0.1:5077`; set `STEAD_VM_REGISTRY` to use another. Where `/tmp` is in RAM, set `TMPDIR=/var/tmp`.
- `scripts/action-smoke.sh` proves that the GitHub Action builds and pushes images and that its scan fails on a known-exploited vulnerability. It needs podman, skopeo, actionlint, yq and jq, but no VM.

Then list the runs that the push started on GitHub for exactly this commit, also in the worktree:

```sh
gh run list --commit "$(git rev-parse HEAD)"
```

Go on only when every run in the list is green. CI and govulncheck must be there. Release check is there only if the push changed a file that it watches.

If a script fails or a run is red, there is no release. Remove the worktree and the branch, here and on GitHub, fix the fault on `main` and start again at step 1:

```sh
cd ../stead &&
  git worktree remove ../stead-vX.Y.Z &&
  git branch -D release-vX.Y.Z &&
  git push origin --delete release-vX.Y.Z
```

If the branch was never pushed, the last command fails with `remote ref does not exist`, and nothing is left to do. If it fails for another reason, repeat it alone, because GitHub refuses the new branch while the old one is there.

## 3. Write the release notes

Read every commit since the last tag:

```sh
git log "$(git describe --tags --abbrev=0)"..HEAD
```

Write the notes to `../notes-vX.Y.Z.md`. What a user must do before updating comes first, under `## Before you update`. The commit messages name it.

## 4. Merge and tag

Get the maintainer's yes to the release commit and the notes. Then fast-forward `main` to that commit and tag it:

```sh
cd ../stead &&
  git pull --ff-only &&
  git merge --ff-only release-vX.Y.Z &&
  git tag vX.Y.Z
```

If `main` has moved, the merge refuses and sets no tag. Then remove the worktree and the branch, here and on GitHub, as in step 2, and start again at step 1, because the tests did not run on what `main` holds now.

After the tag, start the next version:

```sh
sed -i 's/^var version = .*/var version = "X.Y.N-dev"/' cmd/stead/main.go &&
  git commit -m "Start X.Y.N-dev" cmd/stead/main.go
```

## 5. Publish

```sh
git push --atomic origin main vX.Y.Z
```

The tag starts the Release workflow, which publishes the binaries. With `--atomic`, GitHub takes both or neither.

If GitHub refuses the push because `main` has moved there, nothing is published. Undo the tag and both commits, then start again as in step 4:

```sh
git tag -d vX.Y.Z && git reset --keep release-vX.Y.Z~1
```

## 6. Verify the release and add the notes

Wait until the workflow is green:

```sh
gh run list --workflow release.yml --branch vX.Y.Z
```

If its verify job is red, the release is already out: re-run that job, and if it stays red, find out why before anybody uses the release.

If its ci or release job is red, the tag and `main` are already public, so never move or reuse the tag, and don't use step 5's undo. Check with `gh release view vX.Y.Z` whether the release is out:

- If it is published, go on below.
- If it is a draft, the upload broke off. Delete it with `gh release delete vX.Y.Z`, which keeps the tag, because a re-run would leave it and make a second release. Then go on as if there were none.
- If there is none and the cause was temporary, re-run the failed jobs with `gh run rerun --failed <run ID>`. Otherwise remove the worktree and the branch, here and on GitHub, as at the end of this step, fix the fault on `main` and release X.Y.N from step 1. Its notes must also cover vX.Y.Z, because the log in step 3 starts at that tag.

When the release is out, check that GitHub attests the release:

```sh
gh release verify vX.Y.Z
```

Put the notes above the generated changelog. `gh release edit` replaces the whole text, so the file must hold both:

```sh
{
  cat ../notes-vX.Y.Z.md &&
    echo &&
    gh release view vX.Y.Z --json body --jq .body
} >../release-vX.Y.Z.md && gh release edit vX.Y.Z --notes-file ../release-vX.Y.Z.md
```

Remove the worktree and the branch, here and on GitHub:

```sh
git worktree remove ../stead-vX.Y.Z &&
  git branch -d release-vX.Y.Z &&
  git push origin --delete release-vX.Y.Z
```

A published release is locked, so a broken one is followed by a new version and never replaced, but its notes stay editable.

## GoReleaser's version

`version: "v2.20.7"` stands in both `.github/workflows/release.yml` and `.github/workflows/release-check.yml`. Dependabot doesn't raise it, so change both by hand, in one commit.
