# Local validation

Run from the repository root. Keep the checkout on the Linux filesystem in WSL.
The default Compose project is `go-url-shortener`. Only the API listens on a
host port, bound to 127.0.0.1. If port 8080 is busy, pass `API_PORT=18080`
to both `make up` and `make smoke`.

| Command | What it checks |
| --- | --- |
| `make test` | Formats are clean, Go vet and unit tests pass in the builder, and the five external smoke-client tests pass on the host. |
| `make race` | Runs the Go tests with the race detector using the host Go and C toolchains. |
| `make build` | Builds a local runtime image named `go-url-shortener:local`. |
| `make acceptance IMAGE=go-url-shortener:local` | Uses that exact local image in a fresh Compose project with its own volume, credentials and random loopback port. Removes the test stack on exit. |
| `make acceptance` | Builds its own temporary image before running the same checks. |
| `make smoke` | Tests the running API and leaves one synthetic row in its database. |
| `make scan IMAGE=go-url-shortener:local` | Uses the Trivy CLI and fails for High or Critical findings. Supply a pulled digest reference for a registry candidate. |

For native development use the Go toolchain specified in the Dockerfile.
Run `go test -race ./...` with a working C toolchain. The runtime is built
with CGO disabled and runs as UID 10001. The static HTML, JavaScript and CSS
are embedded in the API binary.

## Configuration

| Setting | Binary default | Local Compose behavior |
| --- | --- | --- |
| `ALLOW_ANY_HTTP_DESTINATION` | false | true for the loopback form |
| `ALLOWED_ORIGINS` | https://example.com and http://localhost:8081 | Comma-separated HTTP(S) origins |
| `CACHE_ENABLED` | false | true |
| `CACHE_TTL_SECONDS` | 60 | 1 to 86400 when enabled |
| `REDIS_ADDR` | redis:6379 | Internal Compose DNS |
| `DATABASE_HOST`, `DATABASE_PORT` | postgres, 5432 | Internal Compose DNS |
| `DATABASE_NAME`, `DATABASE_USER` | url_shortener, url_app | Dedicated application login |
| `DATABASE_SSLMODE` | verify-full | disable on the isolated local bridge |
| `APP_REVISION`, `POD_NAME` | local, hostname | Log correlation fields |

Use shell environment variables for these examples. Both boolean switches accept
true or false, ignoring case. Missing or invalid database access makes
`/readyz` fail. Invalid configuration stops startup.

```bash
ALLOW_ANY_HTTP_DESTINATION=false make up
make smoke SMOKE_ARGS="--expect-restricted"
docker compose ps -a
```

The migration exits zero after preparing the schema and grants. Only PostgreSQL
and the bootstrap command receive the admin secret. The app reads
`/run/secrets/app_password`. Setup generates passwords in the private
`.secrets/` directory once. Retain them for the life of the volume.
The bootstrap preserves existing passwords. A schema mismatch aborts the
transaction and rolls back its grants. See [the image contract](container.md)
before attaching a database managed by another project.
If readiness fails, check the migration exit status, database availability
and grants before changing a credential. Never paste real secrets into logs.

## Optional destination check

The core test never visits a destination. Use the separate fixture to check
the destination website itself. Run with the standard local port mapping.

```bash
docker compose --profile test-tools up -d --build --wait redirect-target
make smoke SMOKE_ARGS="--destination http://localhost:8081/demo/ --check-redirect-target"
make down
```

## Interpreting a failure

- `/livez` checks the process. If `/readyz` returns 503, check connectivity,
  the [schema contract](../internal/database/links.sql), table SELECT and INSERT,
  schema USAGE and whether the session is read-only. A direct redirect may still
  succeed when creation is unavailable.
- `X-Lookup-Source` identifies the store used for one redirect. Compare
  `url_shortener_db_reads_total` with `url_shortener_cache_lookups_total`.
- Use `X-Request-ID` to match request start and completion in
  `docker compose logs api`. The JSON records include service, pod and revision.
  Request IDs must never contain secrets. For a specific GET on a short link,
  match `X-Event-ID` to the `event_id` in its completion record.
- If logs stop arriving, inspect `url_shortener_log_failures_total` for queue
  overflow, failed, partial and uncertain writes. A successful write to stdout only confirms the
  local handoff. It cannot prove that a downstream collector stored the record.
