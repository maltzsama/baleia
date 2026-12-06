# Releasing

Releases are automated with [release-please](https://github.com/googleapis/release-please). On every push to `main`:

1. `.github/workflows/release.yml` waits for the `CI` workflow on that commit and starts only when it succeeds, so the gate is the full suite (`-race`, shuffle, every store backend). Release-please then opens or updates a **Release PR** that bumps `.release-please-manifest.json` and writes `CHANGELOG.md` from Conventional Commits.
2. Merging the Release PR creates a **GitHub Release** and a `vX.Y.Z` tag, and the same workflow then publishes:
   - the container image to GHCR (`ghcr.io/<owner>/baleia:vX.Y.Z`), stamped with the release version via `-ldflags` (`internal/version`);
   - the Helm chart to `oci://ghcr.io/<owner>/charts/baleia` and as a `.tgz` asset on the Release.
   The chart carries its Artifact Hub listing: `icon`, `maintainers`, links and the images it scans in `Chart.yaml`, and `deploy/helm/baleia/README.md` as its page. The release replaces `APP_VERSION` in the `artifacthub.io/images` annotation with the release version when it packages the chart. See [Artifact Hub](#artifact-hub).
3. Install the released chart with `helm install baleia oci://ghcr.io/<owner>/charts/baleia --version X.Y.Z`.
4. A failed publish can be retried with `workflow_dispatch`, passing the existing `vX.Y.Z` tag.

Commit conventions drive the version: `feat:` → minor, `fix:` → patch, `feat!:` / `BREAKING CHANGE:` → major.

Do not let a bot rewrite the Release PR body: release-please needs its marker to recognise the merged release. The workflow fails loudly if a `chore(main): release` merge produces no tag, instead of silently reopening the next release with every commit since the bootstrap SHA.

## Artifact Hub

The chart is listed on [Artifact Hub](https://artifacthub.io) as a Helm repository of kind OCI, `oci://ghcr.io/<owner>/charts/baleia`. Artifact Hub indexes new tags on its own, about every 30 minutes; nothing is uploaded to it.

Set up once by the maintainer:

1. Make the GHCR package `charts/baleia` public and linked to the repository. A private package cannot be indexed.
2. On Artifact Hub, open **Control Panel → Repositories → Add**, kind *Helm charts*, with the URL above, and copy the repository ID it assigns.
3. In the repository's **Settings → Secrets and variables → Actions → Variables**, set `ARTIFACTHUB_REPOSITORY_ID`: the matching ID in the metadata is what makes Artifact Hub show the publisher as verified. To also claim ownership of the repository in Artifact Hub, set `ARTIFACTHUB_OWNER_EMAIL` (and `ARTIFACTHUB_OWNER_NAME`), the e-mail of the Artifact Hub account that claims it; both are optional. They are variables rather than files in git because the owner's e-mail becomes public once pushed.

From the next release, the workflow pushes `artifacthub-repo.yml` as the `artifacthub.io` tag next to the chart. Without `ARTIFACTHUB_REPOSITORY_ID` that step is skipped. The `Helm chart` job in CI runs `ah lint` over `deploy/helm`.
