# stead-update Specification

## Purpose
`stead update [app...]` writes the current digest of each app image into the app files of a stead repo, so that Git shows which version a host gets. This spec states which files and images it covers, what it writes and what it prints. It moves no image to a newer tag, and commits nothing. The Fedora base image, the images that a plugin's templates pin and the built-in plugins are not part of it.

## Requirements
### Requirement: Apps to update
`stead update` SHALL cover every app file of the repo in the current folder: in `layers/`, in `images/` and in `plugins/`, also when no image uses the app. With arguments it SHALL cover only the app files with those names, in every folder that has one. A name that no app file has SHALL fail, and stead SHALL then write no file and exit 1.

#### Scenario: Update of every app file
- **WHEN** the user runs `stead update`, image `web` has the app `y`, layer `base` has the app `x` and plugin `spare` has the app `helper`
- **THEN** stead writes a digest into `images/web/apps/y.yml`, `layers/base/apps/x.yml` and `plugins/spare/apps/helper.yml`

#### Scenario: Update of named apps
- **WHEN** the user runs `stead update x`, and both `images/web/apps/x.yml` and `layers/base/apps/x.yml` exist
- **THEN** stead writes digests into these two files and into no other

#### Scenario: Update of an unknown app
- **WHEN** the user runs `stead update y nope` and no app file is named `nope.yml`
- **THEN** stead prints `stead: no app named nope` to stderr, writes no file and exits 1

### Requirement: Check before update
`stead update` SHALL first run every check of `stead check`. On a failure it SHALL print the failures as `stead check` does, look up no image, write no file and exit 1. When `skopeo` is not on `PATH`, it SHALL print one line to stderr that names skopeo, write no file and exit 1.

#### Scenario: Failing check stops the update
- **WHEN** the user runs `stead update` and line 4 of `images/web/apps/y.yml` is `colour: red`
- **THEN** stead prints `images/web/apps/y.yml:4: colour: unknown key`, asks skopeo for nothing and exits 1

#### Scenario: Update without skopeo
- **WHEN** the user runs `stead update` and `PATH` holds no `skopeo`
- **THEN** stead prints a line to stderr that says skopeo is not on `PATH`, writes no file and exits 1

### Requirement: Digest behind the tag
For the image of each app and each pod member, stead SHALL look up the digest that the tag has now, as `stead build` does, with the registry login of the user, and each reference once per run. It SHALL write the image as `<name>:<tag>@<digest>`, with the name and the tag as the user wrote them, and replace a digest that is there.

#### Scenario: Old digest replaced
- **WHEN** the user runs `stead update y`, `images/web/apps/y.yml` sets `image: registry.example.com/y:1@sha256:1111…`, and the registry has `sha256:2222…` for `registry.example.com/y:1`
- **THEN** the line is `image: registry.example.com/y:1@sha256:2222…`

### Requirement: Images without a tag
An image without a tag and without a digest SHALL get `:latest` before the digest, so that later runs follow that tag. An image with a digest and no tag SHALL stay as it is, because nothing says what to follow, and stead SHALL print a line that names it.

#### Scenario: Image without a tag follows latest
- **WHEN** the user runs `stead update y`, `images/web/apps/y.yml` sets `image: registry.example.com:5000/app`, and the registry has `sha256:1111…` for its tag `latest`
- **THEN** the line is `image: registry.example.com:5000/app:latest@sha256:1111…`, and a run after `latest` moved to `sha256:2222…` writes `image: registry.example.com:5000/app:latest@sha256:2222…`

#### Scenario: Digest without a tag stays
- **WHEN** the user runs `stead update y` and `images/web/apps/y.yml` sets `image: registry.example.com/y@sha256:1111…`
- **THEN** the file stays as it is, and stead prints a line with `images/web/apps/y.yml` and `registry.example.com/y@sha256:1111…`

### Requirement: Rest of the file
stead SHALL change only the image values. The comments, quotes, key order, indentation, line ends, byte order mark and mode of the file SHALL stay, and so SHALL the same image text in a comment or in another key. An app file that is a symlink SHALL stay a symlink, and stead SHALL change the file that it points to.

#### Scenario: Update keeps the rest of the file
- **WHEN** the user runs `stead update forum`, and `images/db/apps/forum.yml` has mode 640, CRLF line ends, the comment `# registry.example.com/forum:2 is the forum` and the member line `image:   "registry.example.com/forum:2"   # was registry.example.com/forum:1`
- **THEN** that line is `image:   "registry.example.com/forum:2@sha256:2222…"   # was registry.example.com/forum:1`, and the comment, the line ends and the mode are as before

#### Scenario: App file with a byte order mark
- **WHEN** the user runs `stead update y`, and `images/web/apps/y.yml` starts with a UTF-8 byte order mark and then `image: registry.example.com/y:1`
- **THEN** the file starts with the mark and then `image: registry.example.com/y:1@sha256:2222…`

#### Scenario: App file that is a symlink
- **WHEN** the user runs `stead update one two`, and `images/web/apps/one.yml` and `images/db/apps/two.yml` are symlinks to `shared.yml`
- **THEN** stead writes the digest into `shared.yml` once, and both stay symlinks

### Requirement: All or nothing
stead SHALL write files only after every lookup succeeded. When a lookup fails, it SHALL print one line per failed image with the app file, the image and the last line that skopeo printed, write no file and exit 1. An image value that is not plain text where the file sets `image`, such as a YAML alias, SHALL fail the same way, and so SHALL a lookup that prints anything but `sha256:` and 64 lower-case hex digits.

#### Scenario: One failed lookup writes no file
- **WHEN** the user runs `stead update`, and skopeo exits 1 with `manifest unknown` for `registry.example.com/y:9` of `images/web/apps/y.yml` and finds every other image
- **THEN** stead prints a line that starts with `images/web/apps/y.yml:1: image: ` and holds `registry.example.com/y:9` and `manifest unknown`, writes no file and exits 1

#### Scenario: Digest that is not a sha256
- **WHEN** the user runs `stead update`, and skopeo exits 0 for `registry.example.com/y:1` of `images/web/apps/y.yml` but prints an empty line
- **THEN** stead prints a line that starts with `images/web/apps/y.yml:1: image: ` and holds `registry.example.com/y:1`, writes no file and exits 1

#### Scenario: Image behind a YAML alias
- **WHEN** the user runs `stead update` and `images/web/apps/y.yml` sets `image: *i`, an alias of `registry.example.com/y:1`
- **THEN** stead prints a line that names `images/web/apps/y.yml` and `registry.example.com/y:1`, writes no file and exits 1

### Requirement: File that changes during the update
Before stead writes the first file, it SHALL compare each file that it is about to change with what it read for the checks. When one differs, stead SHALL print a line that names the file and says that it changed while stead update ran, write no file and exit 1.

#### Scenario: App file saved during the update
- **WHEN** the user runs `stead update`, and during the lookups saves `layers/base/apps/x.yml` with `registry.example.com/x:10` in place of `registry.example.com/x:1`
- **THEN** stead prints a line that starts with `layers/base/apps/x.yml: changed while stead update ran`, writes no file and exits 1, and `layers/base/apps/x.yml` is as the user saved it

### Requirement: Update report
stead SHALL print one line per changed image, as `<file>: <image>: <old digest> -> <new digest>`, with each digest cut to 12 hex digits and `no digest` for an image that had none. When it changed no image, it SHALL print `nothing changed`.

#### Scenario: Second update changes nothing
- **WHEN** the user runs `stead update` twice and no tag moved in between
- **THEN** the second run prints `nothing changed`, writes no file and exits 0
