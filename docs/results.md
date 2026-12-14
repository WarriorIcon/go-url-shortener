# Redirect and failure checks

The following checks passed on a local Linux Docker engine using the Compose
versions of PostgreSQL 17 and Redis 8. The [test procedure](local-validation.md)
includes prerequisites and commands.

| Scenario | Observation | How to repeat |
| --- | --- | --- |
| First and repeated reads | A new code returned 307 twice. PostgreSQL answered first, Redis second. Both Location headers preserved the escaped path, query and fragment. | `make acceptance` |
| Redirect identity | With one request ID, five GETs returned five distinct event IDs matching the logs. Two 307s, one 403, one 404 and one 503 produced counter values of 2, 2 and 1. | `make acceptance` |
| Code format | Mixed-case codes with both URL-safe symbols and existing hexadecimal codes resolved. Changing case produced a 404 for an unassigned code. | `make acceptance` |
| Expiry | The default entry had a 60-second lifetime. With a three-second TTL, four requests spanning expiry caused exactly two database reads. | `make acceptance` |
| Redis stopped | Readiness stayed healthy. A new link survived an API restart and Redis served it after recovery and a refill. | `make acceptance` |
| PostgreSQL stopped | Readiness and creation returned 503. Liveness and the embedded UI stayed available. Creation and redirects worked after recovery. | `make acceptance` |
| PostgreSQL alone | The API started without Redis or a collector. Both reads used PostgreSQL. Disabling caching with Redis running gave the same result. | `make acceptance` |
| Schema drift | An unrelated populated table, a missing key, a missing timestamp default and a new required column failed validation. The refused migration preserved the original row and grants. | `make acceptance` |
| Lost database access | Losing SELECT or INSERT, or using a read-only session, changed readiness to 503. Liveness stayed at 200. Restoring access restored readiness. | `make acceptance` |
| Log output blocked or closed | A subprocess survived a broken pipe. Queue overflow, failed, partial and uncertain writes were counted separately. | `make test` |

The checks use synthetic links and inspect the first HTTP response without
following redirects. They cover a single API container and a single database
instance. Multi-replica behavior, recovery from data loss and production
capacity require separate tests.
