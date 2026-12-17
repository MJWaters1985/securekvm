# Making a release

The steps from a tested commit to a published release. The build needs
Linux with podman or docker; signing needs a release YubiKey
([keys/README.md](../keys/README.md)).

## 1. Before tagging

- Everything is committed and pushed, and CI passes on that commit.
- Both boards have run this code: installed to slot B, checked (video,
  keyboard and mouse, the encoder, audio, network, and the GL-RM4PE's
  inputs and front screen), then installed to slot A, ideally as a signed
  update.
- `keys/rollback-index` is raised if this release fixes a hole that an
  older release could be used to reopen (keys/README.md, "Rollback index").
- `docs/RELEASE-NOTES.md` has this release's section, with the version
  filled in.
- `sources.lock` pins the newest Buildroot release (its newest bug-fix
  release, e.g. 2026.11.x) and the newest 6.1 stable merge
  (`kernel/stable/README.md`), and Go is the newest release. Check that
  release's branch for security bumps not yet released. Buildroot releases
  quarterly and each one gets bug fixes only until the next one's first
  bug-fix release, so move to each new release; check that a branch is
  still active before relying on it being long-term.
- The build container (`container/Containerfile`) is on the current Debian
  stable release, pinned to a recent image and the snapshot of the same
  date.
- `scripts/stock-firmware.txt` lists any new stock version GL has
  published, added from GL's own image (see the file's header).

## 2. Tag

```sh
git tag -a v<version> -m "SecureKVM <version>"
git push origin v<version>
```

The version shown on devices and in file names is `git describe` of the
tree that was built, so build from the tag itself, with no local changes.

## 3. Build both boards

On the build machine, in a clean checkout of the tag (with `.git`, so the
version and `SOURCE_DATE_EPOCH` come from the commit):

```sh
scripts/in-container.sh scripts/build-image.sh rm1pe
scripts/in-container.sh scripts/build-image.sh rm4pe
scripts/in-container.sh scripts/source-bundle.sh
```

Copying a tree without `.git` to the builder instead: write `.version`
(`git describe --always --dirty`) and `.source-date-epoch`
(`git log -1 --format=%ct`) into it first.

Check the build:

- The version is the tag, not `-dirty`: `cat out/<board>/version`.
- Ideally a second builder builds the same tag, and
  `scripts/repro-check.sh <theirs> <ours>` reports no differences.

## 4. Release folders and signed bundles

On the computer with the YubiKey, with `out/rm1pe`, `out/rm4pe` and the
source archive copied back from the builder:

```sh
scripts/release-dir.sh rm1pe
scripts/release-dir.sh rm4pe
SIGN_CMD='uv run --script scripts/piv-sign.py' scripts/make-bundle.sh - <signer.pem> rm1pe
SIGN_CMD='uv run --script scripts/piv-sign.py' scripts/make-bundle.sh - <signer.pem> rm4pe
```

`<signer.pem>` is the certificate of the YubiKey that is plugged in
(`ykman list` shows its serial); `make-bundle.sh` refuses a mismatch. Each
signature asks for the PIN and a touch.

Check each bundle the way a user's installer will, from its release
folder:

```sh
sh out/release/rm1pe-<version>/verify-bundle.sh out/release/securekvm-rm1pe-<version>.skvm rm1pe
sh out/release/rm4pe-<version>/verify-bundle.sh out/release/securekvm-rm4pe-<version>.skvm rm4pe
```

Then install each bundle on a device of that board (Settings → System →
Firmware update) to check it before publishing.

## 5. Publish

Create a GitHub release for the tag, with the release notes as its text,
and attach:

- `rm1pe-<version>.tar` and `rm4pe-<version>.tar`: each release folder
  (`tar -cf rm1pe-<version>.tar -C out/release rm1pe-<version>`)
- `securekvm-rm1pe-<version>.skvm`, `securekvm-rm4pe-<version>.skvm` and
  their `.sha256` files
- `securekvm-<version>-source.tar`

The source archive must be published with every release that publishes
images (GPL-2.0 section 3).

## 6. Afterwards

- Update devices you run with the published bundles, not local builds.
- Start the next section of `docs/RELEASE-NOTES.md`.
