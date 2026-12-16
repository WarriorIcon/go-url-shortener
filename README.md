# Go URL Shortener

Create a short link and see how it resolves. PostgreSQL stores the destination.
Redis caches repeat reads. If Redis disappears, existing and new links still
work. Each redirect identifies which store answered it. Its event ID links
the first HTTP response to one structured log record.

[HTTP API](docs/api.yaml) · [Use the image](docs/container.md) · [Publish and verify](docs/release.md) · [Run the checks](docs/local-validation.md) · [Results](docs/results.md) · [Design decisions](docs/decisions.md)

## Start locally

Use Linux or WSL 2 with Docker, Compose v2 or later, Bash, GNU Make and Python 3.10+.
Docker builds the Go binaries. Python runs the local setup and external checks.

```bash
make up
make smoke
```

Open [the form](http://127.0.0.1:8080/) or use the API below. The smoke test
creates a synthetic link, verifies a **307** from PostgreSQL and then Redis,
and checks the exact destination without visiting it.

```bash
curl -sS -X POST http://127.0.0.1:8080/links \
  -H 'Content-Type: application/json' \
  -d '{"url":"https://example.com/a%2Fb?from=demo#part"}'
```

Use the returned `redirect_path` in the next command. The code below is an example.

```bash
curl -i http://127.0.0.1:8080/r/AbCd01-_eFgH
```

```http
HTTP/1.1 307 Temporary Redirect
Location: https://example.com/a%2Fb?from=demo#part
X-Lookup-Source: postgres
X-Event-ID: ZKAHHAMIYJVYC6UHF6AVXZ6PBE
```

Repeat within 60 seconds. The same `Location` should now come from `redis`.
Compare `X-Event-ID` across the two responses. Both attempts have their own
ID, even when you supply the same `X-Request-ID`. Search for either event ID
in `docker compose logs api` to find its completion record.

## What happens when the cache fails?

```mermaid
flowchart LR
  Client -->|POST /links| API[Go service]
  Client -->|GET /r/code| API
  API -->|Create or read on miss| PG[(PostgreSQL)]
  API -->|Look up or refill| Cache[(Redis)]
  API -->|307 + Location| Client
```

```bash
docker compose stop redis
make smoke SMOKE_ARGS="--expect-source postgres"
docker compose start redis
make smoke
```

Readiness checks the schema, read and write grants and whether the database
session is writable. A cache outage leaves the API ready.
See [the metrics](http://127.0.0.1:8080/metrics)
for database reads and cache outcomes. Logs go to stdout. The app has no
dependency on a log collector, Kubernetes, a registry account or cloud services.

Run `make down` to stop the stack. This preserves the database volume and
local passwords. To run without Redis from a stopped stack, use
`make up CACHE_ENABLED=false` and `make smoke CACHE_ENABLED=false`.

**Local use.** The Compose API binds to loopback and accepts ordinary HTTP(S)
destinations. Anyone with a link can see its destination. Use synthetic data.
Before sharing a deployment, set an explicit origin allowlist and add access
and abuse controls. See [configuration and troubleshooting](docs/local-validation.md).
