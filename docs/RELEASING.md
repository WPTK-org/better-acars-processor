# Releasing

Releases are made from version tags on `main`. Only a maintainer tags,
approves and publishes.

## Version numbers

Versions have two numbers. After 3.0.0 comes 3.1, then 3.2, and 3.10 follows
3.9. Fixes and features both take the next number, and there is no `v3.1.0` or
`v3.0.1`. Go does not read a two-number tag as a module version, so
`go install ...@v3.1` does not work: use the binaries or the image.

## Before you tag

A pushed tag cannot be used again, so first check the commit you are about to
tag:

1. `ci` is green for it on `main`. The release workflow refuses it otherwise.
2. The nightly workflow is green for it. Start it with
   `gh workflow run nightly.yaml --ref main`. Its `govulncheck` is the scan the
   release workflow does. Its browser check runs most of `check.py` on Linux and
   keeps the screenshots with the run.
3. The whole browser check passes by hand.

For the last one, run `python scripts/gui-check/check.py`, with Playwright 1.52.0
(`pip install playwright==1.52.0`, then `playwright install chromium`): the
version it last passed with in full, on Windows. It
passes only when every page has no console error, enough contrast in both themes
at 1280 and 390 pixels, and no option name of the schema in the text. It keeps
its screenshots outside the repository (`--out DIR`): copy the ones that changed
into `docs/img` and commit them. Nothing runs it on a tag. See [CONTRIBUTING.md](CONTRIBUTING.md#the-web-interface).

When you tag 3.0.0, change the README's "An actual GUI. Coming soon." to say the
interface is there, in the same commit that you tag. Until then the README says
it is coming soon.

## What a tag does

1. The `release` workflow checks that the tag is a version (`v3.1`,
   `v3.1-rc.1`), that the tagged commit is on `main`, and that `ci` succeeded for
   that commit on `main`. It waits up to an hour for a `ci` that is still running.
   It also scans the commit with `govulncheck`. If one of these fails, nothing is
   built.
2. GoReleaser builds the binaries, `SHA256SUMS` and the release notes. Nothing
   is published yet. The notes list the commits since the newest stable tag
   before this one (before the first, since upstream's v2.0.3), so a release
   candidate and its release list from the same place.
3. The workflow waits for approval of the `release` environment.
4. After approval it makes a **draft** GitHub release with the binaries and
   checksums attached.
5. The workflow waits for approval again, then pushes the container image to
   `ghcr.io/wptk-org/better-acars-processor` for `linux/amd64`, `linux/arm64`
   and `linux/arm/v7`. **The image is public as soon as this job ends**, while
   the GitHub release is still a draft.

A tag with `-` is a prerelease and never moves the `latest` image tag. `latest`
moves only for the highest tag without one.

## Checking a download

Releases carry GitHub build attestations, which say which workflow run built a
file from which commit. With the [GitHub CLI](https://cli.github.com):

```bash
sha256sum --check --ignore-missing SHA256SUMS
gh attestation verify better-acars-processor-linux-amd64 \
  -R WPTK-org/better-acars-processor
gh attestation verify oci://ghcr.io/wptk-org/better-acars-processor:3.0.0 \
  -R WPTK-org/better-acars-processor
```

## Rebuilding a release

The binaries are reproducible: the same commit, Go version (from `go.mod`) and
GoReleaser version (from `release.yaml`) give the same bytes. The build time in
`-version` is the commit's time.

```bash
git checkout v3.0.0
GORELEASER_CURRENT_TAG=v3.0.0 goreleaser release --clean --skip=publish
diff <(sort dist/SHA256SUMS) <(sort /path/to/downloaded/SHA256SUMS)
```

The images are not promised to be identical byte for byte.

## Make releases immutable

Once, by hand: **Settings** > **General** > **Releases** > **Enable release
immutability**. A published release then cannot have its files or tag changed.
It does not cover releases published before it was turned on.

## Draft, attach, publish

1. Move the `[Unreleased]` notes in `docs/CHANGELOG.md` under the new version, by
   pull request.
2. Tag the commit on `main` and push the tag:

   ```bash
   git fetch origin
   git tag v3.0.0 origin/main
   git push origin v3.0.0
   ```

3. In **Actions**, open the `release` run and approve the `release`
   environment once. This makes the draft and nothing else.
4. Open the draft under **Releases**. Edit the notes. Attach anything else the
   release needs now: a published release takes no more files. Check the files as
   in step 5 of [the candidate's list](#testing-with-a-release-candidate).
5. Only when the files are good, approve the `release` environment again. This
   pushes the image, which is public at once, and moves `latest` to it.
6. Check the image as in step 6 of that list. `latest` must now have the same
   digest as the version. The first time, the package must be made public, or
   nobody else can pull it.
7. Publish the draft.

If the workflow stopped because `ci` failed, and the commit is not at fault, run
`ci` for it again. When it is green, choose **Re-run failed jobs** in the
`release` run: the tag stays good.

## After 3.0.0 is published

Until then the install steps build from source, because there is no `latest`
image to pull. Once the release is published and the package is public, change
this by pull request:

- `examples/docker-compose.yml`: replace `build: ..` and its comment with
  `image: ghcr.io/wptk-org/better-acars-processor:${BAP_VERSION:-latest}`.
- `examples/.env.example`: add `BAP_VERSION=latest`, the image tag.
- `README.md`: drop the comment about building on `docker compose up -d`.
- `docs/install.md`: use the published image in "The Compose example" (with
  `BAP_VERSION` in the table) and "The image on its own", and drop the "no
  release to download yet" sentence.
- `docs/windows.md` and `docs/UPGRADING.md`: drop the "not released yet" notes.
- Delete this section.

## A bad release

Never move, delete or reuse a tag, and never replace the files of a published
release. Fix the problem on `main` and release the next number (`v3.1`, or
the next `-rc`). Say what was wrong in the notes of the bad release. A draft
that was never published can be deleted, but its number stays used if the image
was pushed.

## Testing with a release candidate

Do this before v3.0.0, and after any change to the release workflow or the
image. Both have changed since `v3.0.0-rc.3`, so v3.0.0 needs one more.

1. Do what [Before you tag](#before-you-tag) says for the head of `main`.
2. Push the tag:

   ```bash
   git fetch origin
   git tag v3.0.0-rc.1 origin/main
   git push origin v3.0.0-rc.1
   ```

3. Approve the `release` environment in the run. The `draft GitHub release`
   job should end with a draft marked as a prerelease.
4. Approve again for the `container image` job.
5. Check the binaries:

   ```bash
   mkdir rc && cd rc
   gh release download v3.0.0-rc.1 -R WPTK-org/better-acars-processor
   sha256sum --check SHA256SUMS
   gh attestation verify better-acars-processor-linux-amd64 \
     -R WPTK-org/better-acars-processor
   chmod +x better-acars-processor-linux-amd64
   ./better-acars-processor-linux-amd64 -version
   ```

   There should be seven binaries and `SHA256SUMS`, and `-version` should name
   `v3.0.0-rc.1`.
6. Check the image. The first time, make the package public under the
   organization's **Packages**.

   ```bash
   docker buildx imagetools inspect ghcr.io/wptk-org/better-acars-processor:3.0.0-rc.1
   docker run --rm ghcr.io/wptk-org/better-acars-processor:3.0.0-rc.1 /better-acars-processor -version
   ```

   It should list the three platforms, and `latest` should not exist or should
   be unchanged.
7. Run it with a copy of a real setup: a folder holding `config.yaml`, owned by
   user 10001, mounted at `/data` (see [UPGRADING.md](UPGRADING.md)). Do it on a
   Raspberry Pi too, and open the interface there: `ci` starts only the
   `linux/amd64` image.
8. On Windows, install the service as [docs/windows.md](windows.md) says
   with the downloaded `.exe`, then stop it and read the log.
9. Delete the draft, or publish it as a prerelease. Either way the next try is
   `v3.0.0-rc.2`.

If a job fails before anything was published, fix it on `main` and tag the next
number.
