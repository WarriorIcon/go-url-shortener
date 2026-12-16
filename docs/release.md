# Publish and verify a shortener image

The [Shortener image workflow](../.github/workflows/release.yml) runs on
manual dispatch from `main` in `WarriorIcon/go-url-shortener`. The ordinary
pull request checks have no publication step. The release targets Linux amd64.

## Publish a reviewed commit

1. Confirm the expected commit is on `main` and review its validation results.
   Open **Actions → Shortener image → Run workflow**. Select `main`, choose
   **publish**, leave **digest** empty and run it.
2. Check the run's commit SHA. The candidate job tests the Go code, builds
   the runtime image once and runs acceptance against that image. A
   [checksum-pinned Trivy scan](../scripts/scan-release.sh) of the Docker
   archive blocks publication on High or Critical vulnerabilities or scanner errors. The
   runtime archive is a public-repository workflow artifact with one-day
   retention. Keep all private inputs outside the image.
3. The publisher checks the artifact digest and tested Docker image ID.
   Only this job has package write access. It uses GitHub's temporary
   workflow token, pushes to GitHub Container Registry (GHCR) and pulls
   the result by digest to confirm the same image ID.
4. Copy the **Deploy** reference from the run summary. It will have the form
   `ghcr.io/warrioricon/go-url-shortener@sha256:<64 hex digits>`.
   The tag includes the full Git SHA, run ID and attempt for traceability.
   Pin the registry digest for deployments and use the same reference for
   the API and migration job.

If an existing package rejects the push, check its **Manage Actions access**
settings and the repository's permission to publish the package. Never paste
a token into the workflow inputs. See GitHub's [Container registry guide](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry).

## Confirm anonymous access

New personal packages default to private, even for a public repository.
**Making a package public is irreversible.** Review the contents and all
versions first. If public distribution is intended, open your GitHub profile,
choose **Packages → go-url-shortener → Package settings**, then change the
package visibility to **Public** and confirm. See GitHub's
[package visibility instructions](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#configuring-visibility-of-packages-for-your-personal-account).

Run **Shortener image** again on `main`. Choose **verify-public** and enter
only `sha256:…` from the publishing summary. A fresh runner pulls that digest
with an empty Docker configuration, runs acceptance and scans the pulled image again.
Require a green **verify-public** job before deploying without a pull secret.

To repeat the check from a clean Linux amd64 checkout with Docker Compose,
set `IMAGE` to the full **Deploy** reference and run from the repository root.

```bash
(
  set -eu
  [[ "${IMAGE:?Set IMAGE to the full deployment reference}" =~ ^ghcr\.io/warrioricon/go-url-shortener@sha256:[0-9a-f]{64}$ ]]
  anonymous=$(mktemp -d)
  trap 'rmdir "$anonymous"' EXIT
  docker --config "$anonymous" image pull "$IMAGE"
  make acceptance IMAGE="$IMAGE"
)
```

The [container contract](container.md) covers database credentials,
migration, health checks and client behavior.
