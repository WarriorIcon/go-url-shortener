# Run the image in another project

One image contains the shortener and a separate PostgreSQL bootstrap command.
The API listens on port 8080, runs as UID and GID 10001 and supports a
read-only root filesystem. It needs PostgreSQL and an application password
file. Redis and a log collector are optional.

## Verify a local candidate

Run from this repository with Docker Compose, GNU Make, Bash and Python 3.10+.

```bash
make build
make acceptance IMAGE=go-url-shortener:local
```

For a published candidate, pull its full repository and digest reference first,
then pass that same reference as `IMAGE`. The suite uses a new database, starts
the API without Redis and verifies two PostgreSQL reads. It then exercises
the same image with Redis enabled. It never uses another project's credentials
or data volume. A locally built image only establishes local behavior.

## Start a consumer

1. Give the workload a dedicated database. Provide `DATABASE_HOST`,
   `DATABASE_PORT`, `DATABASE_NAME`, `DATABASE_USER` and `DATABASE_SSLMODE`.
   Supply the application password as a file readable by UID 10001 at
   `DATABASE_PASSWORD_FILE` (default `/run/secrets/app_password`).
2. Run `/migrate` once from the same image. Only this job needs
   `DATABASE_ADMIN` (default `postgres`) and `DATABASE_ADMIN_PASSWORD_FILE`
   (default `/run/secrets/postgres_password`). It may create a login, changes
   CREATE privileges on the public schema and prepares `public.links`. Existing
   passwords are preserved. Wait for exit code zero. If an existing schema
   is incompatible, use a separate database or plan a data migration.
3. Start the default command `/shortener` with only the application credential.
   Set `CACHE_ENABLED=false`, `ALLOW_ANY_HTTP_DESTINATION=false` and
   `ALLOWED_ORIGINS=https://example.com` for a reproducible exercise. See the
   [configuration table](local-validation.md#configuration) for defaults.
4. Use HTTP GET `/livez` for liveness and `/readyz` for readiness. For a
   container health check, run `/shortener healthcheck` directly. The image
   has no shell or wget. Allow at least 25 seconds for graceful shutdown.

## Check one request from the outside

With `BASE_URL` set to the running API, run the independent smoke client.

```bash
python3 scripts/smoke.py --base-url "$BASE_URL" --expect-restricted --expect-source postgres
```

The [HTTP API](api.yaml) accepts `POST /links` with a single `url` field.
Treat the returned `redirect_path` as opaque. Verify a GET on that path returns
307 and exactly the original Location without following the redirect.

## Collect telemetry

The API emits newline-delimited JSON on stdout. Match the response
`X-Event-ID` to `event_id` in a completed GET on the redirect route. A
caller can reuse `X-Request-ID` across several attempts. The server generates
its own event ID regardless of any caller-supplied event or tenant header.

This example uses synthetic values.

```json
{
  "time": "2026-12-14T12:00:00Z",
  "level": "INFO",
  "msg": "request_completed",
  "service": "shortener",
  "revision": "local",
  "pod": "app-1",
  "method": "GET",
  "route": "/r/{code}",
  "request_id": "client-42",
  "event_id": "ZKAHHAMIYJVYC6UHF6AVXZ6PBE",
  "status": 307,
  "duration_ms": 1.5,
  "reason": "redirect"
}
```

| HTTP response | Reason | Meaning |
| --- | --- | --- |
| 307 | `redirect` | The destination passed the current policy. |
| 403 | `destination_forbidden` | The stored destination is no longer allowed. |
| 404 | `not_found` | The code is malformed or unknown. |
| 503 | `db_lookup_failed` | The database lookup failed. |

Preserve event IDs during replay. Scope identity by trusted project and
source metadata at collection. Exclude request starts, HEAD, health probes,
the form and scrapes when comparing redirect logs with metrics.

Scrape `/metrics`. The three `redirect_requests_total` series have a
`status_class` label of `3xx`, `4xx` or `5xx` and start at zero. Each
completed redirect attempt increments one series. An upstream error
that never reaches the app increments none. The separate
`url_shortener_http_requests_total` counter includes general HTTP traffic
and exact status codes.

The `reason` label on `url_shortener_log_failures_total` distinguishes
`queue_full` (dropped before writing), `write_error` (zero progress),
`partial_write` (a prefix was written) and `uncertain_write` (an inconsistent
byte count or a full count with an error). These counters cover local output.
Check delivery at the destination independently.
