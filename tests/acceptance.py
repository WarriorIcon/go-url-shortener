"""Exercise a disposable Compose stack. No request follows a redirect."""

import argparse
from http.client import HTTPConnection, HTTPException
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import uuid

from database_checks import check_database, sql


ROOT = Path(__file__).resolve().parents[1]
DESTINATION = "https://example.com/a%2Fb?test=private-canary%2Bvalue&n=1#part"
UNAVAILABLE = 'url_shortener_cache_lookups_total{outcome="unavailable"}'


def require(condition, message):
    if not condition:
        raise AssertionError(message)


class Stack:
    def __init__(self, secrets, image):
        self.project = "shortener-test-" + uuid.uuid4().hex[:12]
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("COMPOSE_")}
        self.env.pop("CACHE_TTL_SECONDS", None)  # Check the real default first.
        self.env.update(
            API_IMAGE=image or self.project + ":test", API_PORT="0",
            SECRETS_DIR=secrets, CACHE_ENABLED="true", ALLOW_ANY_HTTP_DESTINATION="false",
            ALLOWED_ORIGINS="https://example.com", NO_PROXY="127.0.0.1", no_proxy="127.0.0.1",
        )

    def run(self, *args, timeout=120, **kwargs):
        return subprocess.run(args, check=True, cwd=ROOT, env=self.env,
                              timeout=timeout, text=True, **kwargs)

    def compose(self, *args, **kwargs):
        return self.run("docker", "compose", "--env-file", os.devnull, "-f", "compose.yaml",
                        "-p", self.project, *args, **kwargs)

    def up(self, *services):
        self.compose("up", "--wait", "--wait-timeout", "90", "--no-build",
                     "--pull", "never", *services)

    def connect(self, expected_ready=200):
        address = self.compose("port", "api", "8080", stdout=subprocess.PIPE).stdout.strip()
        host, port = address.rsplit(":", 1)
        require(host == "127.0.0.1", "API must bind only to loopback")
        self.port = int(port)
        deadline = time.monotonic() + 30
        while True:
            try:
                self.request("/readyz", expected_ready)
                return
            except (OSError, HTTPException, AssertionError):
                if time.monotonic() >= deadline:
                    raise
                time.sleep(0.25)

    def request(self, path, expected=200, *, create=False, request_id=None, event_id=None):
        # http.client sends a single request directly to the test API, ignoring proxies.
        conn = HTTPConnection("127.0.0.1", self.port, timeout=6)
        headers = {"X-Request-ID": request_id} if request_id else {}
        if event_id:
            headers["X-Event-ID"] = event_id
        try:
            if create:
                headers["Content-Type"] = "application/json"
                conn.request("POST", path, json.dumps({"url": DESTINATION}), headers)
            else:
                conn.request("GET", path, headers=headers)
            response = conn.getresponse()
            body = response.read()
            require(response.status == expected, f"{path}: expected {expected}, got {response.status}")
            if request_id:
                require(response.getheader("X-Request-ID") == request_id, "request ID changed")
            return response.headers, body
        finally:
            conn.close()

    def smoke(self, source="redis"):
        self.run(sys.executable, "scripts/smoke.py", "--base-url", f"http://127.0.0.1:{self.port}",
                 "--destination", DESTINATION, "--expect-restricted", "--expect-source", source)

    def create(self, request_id=None):
        _, body = self.request("/links", 201, create=True, request_id=request_id)
        code = json.loads(body)["code"]
        require(re.fullmatch(r"[A-Za-z0-9_-]{12}", code), "expected 12 Base64URL characters")
        return code

    def lookup(self, code, source):
        headers, _ = self.request("/r/" + code, 307)
        require(headers.get("Location") == DESTINATION, "destination changed")
        actual = headers.get("X-Lookup-Source")
        require(actual == source, f"expected {source} lookup, got {actual}")

    def counter(self, name):
        _, metrics = self.request("/metrics")
        for line in metrics.decode().splitlines():
            if line.startswith(name + " "):
                return float(line.split()[1])
        if name == UNAVAILABLE:  # No sample before the first Redis failure.
            return 0
        raise AssertionError(f"missing counter {name}")

    def ttl(self, code):
        result = self.compose("exec", "-T", "redis", "redis-cli", "TTL", "link:" + code,
                              stdout=subprocess.PIPE, timeout=10)
        return int(result.stdout)


def check_postgres_only(stack):
    # Start with no cache or collector, even transiently. The migration runs once.
    stack.env["CACHE_ENABLED"] = "false"
    stack.compose("up", "--wait", "postgres", timeout=300)
    stack.up("api")
    stack.connect()
    services = stack.compose("ps", "--all", "--services", stdout=subprocess.PIPE).stdout
    require({"api", "postgres"} <= set(services.splitlines()) <= {"api", "postgres", "migrate"},
            "expected only the API, PostgreSQL and the one-shot migration")
    check_redirect_events(stack)
    stack.smoke("postgres")
    print("PASS PostgreSQL-only cold start without Redis or a collector", flush=True)


def check_completion_log(stack, request_id, **expected):
    # The HTTP response can arrive before the asynchronous log writer flushes.
    deadline = time.monotonic() + 10
    while (remaining := deadline - time.monotonic()) > 0:
        logs = stack.compose("logs", "--no-color", "--no-log-prefix", "api", timeout=remaining,
                             stdout=subprocess.PIPE, stderr=subprocess.STDOUT).stdout
        require("private-canary" not in logs, "destination query leaked into API logs")
        for line in logs.splitlines():
            try:
                event = json.loads(line)
            except json.JSONDecodeError:
                continue  # Compose can include non-JSON diagnostics.
            if (isinstance(event, dict) and event.get("msg") == "request_completed"
                    and event.get("request_id") == request_id):
                if "event_id" in expected and event.get("event_id") != expected["event_id"]:
                    continue  # The same request ID can appear on multiple redirects.
                for field, value in expected.items():
                    require(event.get(field) == value, f"unexpected {field} in completion log")
                duration = event.get("duration_ms")
                require(type(duration) in (int, float) and duration >= 0, "invalid duration_ms")
                return
        time.sleep(min(0.25, max(0, deadline - time.monotonic())))
    raise AssertionError("no matching request_completed event in API logs within 10 seconds")


def check_redirect_events(stack):
    # No redirects have run yet, so the three series must exist at zero.
    def counts():
        return [stack.counter(f'redirect_requests_total{{status_class="{group}xx"}}')
                for group in (3, 4, 5)]

    require(counts() == [0, 0, 0], "expected zero redirect counters on cold start")
    sql(stack, """
        INSERT INTO public.links (code, url) VALUES
            ('AbCd01-_eFgH', 'https://example.com/a%2Fb?x=1#part'),
            ('5a0dcedf2569', 'https://example.com/legacy%2Fhex'),
            ('Policy01-_Ab', 'https://unapproved.invalid/private-canary')
    """)
    request_id = stack.project + "-redirect"
    supplied_id = uuid.uuid4().hex
    seen = set()

    def check(code, status, reason, destination=None):
        headers, _ = stack.request("/r/" + code, status, request_id=request_id, event_id=supplied_id)
        require(headers.get("Location") == destination, f"unexpected Location on {status}")
        event_id = headers.get("X-Event-ID")
        require(event_id and event_id != supplied_id and event_id not in seen,
                "expected a fresh server-generated event ID")
        seen.add(event_id)
        check_completion_log(stack, request_id, event_id=event_id, method="GET", route="/r/{code}",
                             status=status, reason=reason)

    check("AbCd01-_eFgH", 307, "redirect", "https://example.com/a%2Fb?x=1#part")
    check("5a0dcedf2569", 307, "redirect", "https://example.com/legacy%2Fhex")
    check("abcd01-_efgh", 404, "not_found")
    check("Policy01-_Ab", 403, "destination_forbidden")
    stack.compose("stop", "postgres")
    check("AbCd01-_eFgH", 503, "db_lookup_failed")
    require(counts() == [2, 2, 1], "redirect counters disagree with observed responses")
    stack.up("postgres")
    stack.connect()
    print("PASS case-sensitive codes, legacy links and correlated 307, 403, 404 and 503 events", flush=True)


def check_contract(stack):
    stack.smoke()
    code = stack.create(request_id=stack.project)
    stack.lookup(code, "postgres")
    require(55 <= stack.ttl(code) <= 60, "expected a fresh 60-second cache entry")
    check_completion_log(stack, stack.project, method="POST", route="/links", status=201)
    print("PASS restricted origin, exact redirect, default TTL and redacted logs", flush=True)


def check_expiry(stack):
    stack.env["CACHE_TTL_SECONDS"] = "3"
    stack.up("--no-deps", "api")
    stack.connect()
    code = stack.create()
    reads = "url_shortener_db_reads_total"
    before = stack.counter(reads)
    stack.lookup(code, "postgres")
    stack.lookup(code, "redis")
    deadline = time.monotonic() + 10
    while stack.ttl(code) != -2:  # Redis returns -2 once the key no longer exists.
        require(time.monotonic() < deadline, "cache entry did not expire")
        time.sleep(0.25)
    stack.lookup(code, "postgres")
    stack.lookup(code, "redis")
    require(stack.counter(reads) - before == 2, "four lookups should cost two database reads")
    print("PASS expiry and refill with exactly two database reads", flush=True)


def check_redis_outage(stack):
    code = stack.create()
    stack.lookup(code, "postgres")
    stack.lookup(code, "redis")
    before = stack.counter(UNAVAILABLE)
    stack.compose("stop", "redis")
    stack.request("/readyz")
    stack.lookup(code, "postgres")
    require(stack.counter(UNAVAILABLE) > before, "Redis failure not counted")
    stack.smoke("postgres")
    new_code = stack.create()
    stack.compose("restart", "--no-deps", "api")
    stack.connect()
    stack.lookup(new_code, "postgres")
    stack.up("redis")
    stack.lookup(new_code, "postgres")
    stack.lookup(new_code, "redis")
    print("PASS Redis outage, persistence across API restart and cache recovery", flush=True)


def check_postgres_outage(stack):
    stack.compose("stop", "postgres")
    stack.request("/livez")
    stack.request("/readyz", 503)
    stack.request("/links", 503, create=True)
    for path in ("/", "/static/app.css", "/static/app.js"):
        stack.request(path)
    stack.up("postgres")
    stack.connect()
    stack.smoke()
    print("PASS PostgreSQL outage, independent liveness and successful recovery", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", help="Use a local image reference without pulling or building it")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as secrets:
        stack = Stack(secrets, args.image)
        print(f"Temporary Compose project: {stack.project}", flush=True)
        stack.run("bash", "scripts/setup-local.sh")
        built = False
        try:
            if not args.image:
                stack.compose("build", "api", timeout=900)
                built = True
            # Only the two database images may be pulled when testing a supplied candidate.
            check_postgres_only(stack)
            check_database(stack)
            stack.env["CACHE_ENABLED"] = "true"
            stack.compose("up", "--wait", "redis", timeout=300)
            stack.up("--no-deps", "api")
            stack.connect()
            check_contract(stack)
            check_expiry(stack)
            check_redis_outage(stack)
            check_postgres_outage(stack)
            stack.env["CACHE_ENABLED"] = "false"
            stack.up("--no-deps", "api")
            stack.connect()
            stack.smoke("postgres")
            print("PASS cache disabled while Redis is reachable", flush=True)
        finally:
            stack.compose("down", "--volumes")
            if built:
                stack.run("docker", "image", "rm", stack.env["API_IMAGE"])


if __name__ == "__main__":
    main()
