# Design decisions

## A redirect is a first-hop contract

The service accepts one ASCII HTTP(S) destination of up to 2,048 bytes.
It stores the original string, preserving escaping, query and fragment. The
domain checks the scheme, host and effective port against the current origin
policy on creation and every read. A cached destination can become disallowed
after configuration changes. In that case the client gets a 403 with no
Location header. The service never fetches destinations.

Nine cryptographically random bytes yield twelve unpadded Base64URL characters
(72 bits). Codes are case-sensitive. Twelve-character hexadecimal codes remain
valid because they use a subset of the same alphabet. PostgreSQL
enforces uniqueness. An insert collision triggers a fresh code, up to three
attempts total. Short codes are public identifiers. They carry no authority.

## One service with replaceable dependencies

- [Service entry point](../api/services/shortener/main.go) wires configuration,
  adapters, JSON logging, Prometheus and graceful shutdown.
- [HTTP handlers](../app/http.go) translate requests, statuses and headers.
- [Link domain](../business/domain/linkbus/linkbus.go) owns creation, resolution
  and policy. Small interfaces let its tests model failures without a network.
- [Adapters](../business/domain/linkbus/stores/) implement PostgreSQL storage
  and optional Redis caching. The [bootstrap command](../api/tooling/migrate/main.go)
  runs separately. API replicas need no schema ownership.

This layout draws on [Ardan Labs Service](https://github.com/ardanlabs/service)
and [Three Dots Labs' repository pattern](https://threedots.tech/post/repository-pattern-in-go/).

## Cache misses and outages

The first read of a new code reaches PostgreSQL. Cache lookups and refills
have a 200 ms budget each. A failed read skips the refill. A failed refill
increments no database workload on that request and records a warning.
Cache hits can still resolve during a database outage, but new links require
PostgreSQL. Readiness reflects that full contract.

## Readiness covers creation and resolution

The same Service handles both operations. A read-only PostgreSQL session or
a lost INSERT grant makes it unready, even if a direct read still works.
A router that removes unready replicas can also stop serving redirects when
all replicas share that failure. A deployment that needs independent read
availability should route the operations separately.

The migration and probe use one [metadata check](../internal/database/links.sql).
It expects the primary key on code, the required non-null columns and timestamp
default, and permits extra columns the application can omit. Bootstrap runs
it before commit. Probes use the current application login without creating
rows. The external smoke test still needs to exercise a real write and read.

## One event for each redirect attempt

Each GET handled by `/r/{code}` gets an application-generated event ID before
the lookup. The client receives that ID even on errors, and the completion
record contains the same ID. A request ID can span several attempts.
Only the collector can associate a workload with a trusted deployment and
tenant. An upstream rejection never reaches the application and must be
measured by the upstream component.

## Logging under pressure

The API emits a bounded set of metric labels and never logs destination URLs.
A queue buffers up to 256 log records. If stdout stalls, excess records are
dropped and counted. The writer attempts each record once. Retrying a partial
write could duplicate bytes already delivered. An error after a reported full
write leaves the outcome uncertain. See the [counter definitions](container.md#collect-telemetry).
Shutdown allows up to 20 seconds to drain HTTP requests
and one second for pending logs. Deployments that require guaranteed log
delivery need a separate durable collection strategy.
