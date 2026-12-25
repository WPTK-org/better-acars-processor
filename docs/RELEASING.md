# Releasing

Releases are made from version tags on `main`. Only a maintainer tags and
publishes.

## Version numbers

Versions have two numbers. After 3.0.0 comes 3.1, then 3.2, and 3.10 follows
3.9. Fixes and features both take the next number, and there is no `v3.1.0` or
`v3.0.1`. Go does not read a two-number tag as a module version, so
`go install ...@v3.1` does not work, and `@latest` stays at 3.0.0: use the
binaries or the image.

## Before you tag

A pushed tag cannot be used again, so first check the commit you are about to
tag:

1. The [versions that only a person updates](#versions-that-only-a-person-updates)
   are the ones you want.
2. `ci` is green for it on `main`. The release workflow refuses it otherwise.
3. The nightly workflow is green for it. Start it with
   `gh workflow run nightly.yaml --ref main`. Its `govulncheck` is the scan the
   release workflow does. Its browser check runs `check.py` on Linux and keeps
   the screenshots with the run. Its `fuzz` job tries random input for a minute on
   each fuzz target. What one failed on is in the run's artifact `fuzz-failures`.
4. The whole browser check passes by hand.

For the last one, run `python scripts/gui-check/check.py`, with Playwright 1.52.0
(`pip install playwright==1.52.0`, then `playwright install chromium`): the
version it last passed with in full, on Windows. It
passes only when every page has no console error, enough contrast in both themes
at 1280 and 390 pixels, and no option name of the schema in the text. It keeps
its screenshots outside the repository (`--out DIR`): copy the ones that changed
into `docs/img` and commit them. Nothing runs it on a tag. See [CONTRIBUTING.md](CONTRIBUTING.md#the-web-interface).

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
3. It makes a **draft** GitHub release with the binaries, the
   checksums and the licence texts attached. An older draft of the same tag is
   deleted first.
4. It pushes the container image to
   `ghcr.io/wptk-org/better-acars-processor` for `linux/amd64`, `linux/arm64`
   and `linux/arm/v7`, and attests it. **Nothing waits for approval: anyone can
   pull the image as soon as it is pushed**, while the GitHub release is still a
   draft.

Steps 3 and 4 run in the `release` environment, which only a tag that starts with
`v` can use.

A tag with `-` is a prerelease and never moves the `latest` image tag. `latest`
moves only for the highest tag without one.

## Versions that only a person updates

Dependabot opens pull requests for the Go modules, the images in the `Dockerfile`,
the packages of `decoder` and the actions. It does not see these. Look at their
releases before you tag, and change a version by pull request:

| What | Where |
| --- | --- |
| Go for the binaries and the tests | `go.mod`. The image's Go is in the `Dockerfile` |
| BuildKit and the SBOM scanner | `.github/workflows/release.yaml`, version and digest |
| GoReleaser | `.github/workflows/release.yaml`, and twice in `ci.yaml` |
| golangci-lint, go-licenses | `.github/workflows/ci.yaml` |
| MariaDB for the tests | `.github/workflows/ci.yaml`, version and digest |
| govulncheck | `.github/scripts/govulncheck.sh` |
| gh-actions-lock | `.github/scripts/actions-lock.sh`, version and SHA-256 |
| Playwright | `.github/workflows/nightly.yaml`, and [Before you tag](#before-you-tag) |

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

Name the version once, and again in each new terminal. Every command of this list
and of the candidate's list uses it:

```bash
TAG=v3.1
```

1. Move the `[Unreleased]` notes in `docs/CHANGELOG.md` under the new version, by
   pull request.
2. Do what [Before you tag](#before-you-tag) says for the new head of `main`.
3. Tag that commit and push the tag:

   ```bash
   git fetch origin
   git tag "$TAG" origin/main
   git push origin "$TAG"
   ```

4. Wait for the `release` run to end. It makes the draft, pushes the image and moves
   `latest` to it.
5. Open the draft under **Releases**. Edit the notes. Attach anything else the
   release needs now: a published release takes no more files. Check the files as
   in step 3 of [the candidate's list](#testing-with-a-release-candidate).

   If they are not good, delete the draft, fix the fault on `main` and tag the next
   number soon: until then `latest` is the faulty image.
6. Check the image as in step 4 of that list. `latest` must now have the same
   digest as the version.
7. Publish the draft.

## When the release workflow stops

The tag stays good when the commit is not at fault. **Re-run failed jobs** in the
`release` run starts the jobs that stopped again. GitHub allows that for 30 days.

- `ci` failed on the commit for a reason outside it: run `ci` for it again. When
  it is green, re-run the failed jobs.
- `check` or `govulncheck` stopped for another reason (cancelled, timed out, a
  service was down): re-run the failed jobs.
- `draft GitHub release` stopped: re-run the failed jobs. The new draft takes the
  place of the unfinished one.
- `container image` stopped: look first whether the image was pushed:

  ```bash
  docker buildx imagetools inspect "ghcr.io/wptk-org/better-acars-processor:${TAG#v}"
  ```

  Re-run the failed jobs only if the answer is `not found`. After any other error
  look at the organization's **Packages** page. If the image is there, do not run
  the job again: it would push another image, with another digest, under a version
  that people may have. Delete the draft and release the next number.
- `attest the image` stopped: re-run the failed jobs. It attests the image that was
  pushed. Do not use **Re-run all jobs**: that builds and pushes a new one.
- `ci` is no longer listed for the commit: release a newer commit, with the next
  number.
- The commit is at fault: fix it on `main` and tag the next number.

## A bad release

Never move, delete or reuse a tag, and never replace the files of a published
release. Fix the problem on `main` and release the next number (`v3.1`, or
the next `-rc`). Say what was wrong in the notes of the bad release. A draft
that was never published can be deleted, but its number stays used.

## Testing with a release candidate

Do this after any change to the release workflow or the image, before you tag the
version: a version's image is public as soon as it is pushed, and `latest` moves to
it. Name the candidate once, and again in each new terminal, with a number that has
no tag yet:

```bash
TAG=v3.1-rc.1
```

1. Do what [Before you tag](#before-you-tag) says for the head of `main`.
2. Push the tag:

   ```bash
   git fetch origin
   git tag "$TAG" origin/main
   git push origin "$TAG"
   ```

   The `release` run should end with a draft marked as a prerelease, and with the
   image.
3. Check the binaries, in a new folder:

   ```bash
   mkdir "$TAG" && cd "$TAG"
   gh release download "$TAG" -R WPTK-org/better-acars-processor
   sha256sum --check SHA256SUMS
   gh attestation verify better-acars-processor-linux-amd64 \
     -R WPTK-org/better-acars-processor
   chmod +x better-acars-processor-linux-amd64
   ./better-acars-processor-linux-amd64 -version
   ```

   There should be seven binaries, `SHA256SUMS` and three licence texts, which
   `SHA256SUMS` does not list: `LICENSE`, `THIRD_PARTY_LICENSES.txt` and
   `THIRD_PARTY_DATA.md`. `-version` should name the tag.
4. Check the image:

   ```bash
   docker buildx imagetools inspect "ghcr.io/wptk-org/better-acars-processor:${TAG#v}"
   docker run --rm "ghcr.io/wptk-org/better-acars-processor:${TAG#v}" /better-acars-processor -version
   ```

   It should list the three platforms. A candidate leaves `latest` as it was.
5. Run it with a copy of a real setup: a folder holding `config.yaml`, owned by
   user 10001, mounted at `/data` (see [UPGRADING.md](UPGRADING.md)). Do it on a
   Raspberry Pi too, and open the interface there: `ci` starts only the
   `linux/amd64` image.
6. On Windows, install the service as [docs/windows.md](windows.md) says
   with the downloaded `.exe`, then stop it and read the log.
7. Delete the draft, or publish it as a prerelease. Either way the next try gets
   the next number.

If a job stops, see [When the release workflow stops](#when-the-release-workflow-stops).
