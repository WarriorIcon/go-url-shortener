#!/usr/bin/env python3
"""Check the shortener's HTTP contract without following redirects or requesting its destination."""

import argparse
from dataclasses import dataclass
from email.message import Message
import json
import re
import sys
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener
import uuid


DEFAULT_DESTINATION = "https://example.com/some/long/path?campaign=devops-home-lab"


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class SmokeFailure(Exception):
    pass


@dataclass
class Response:
    status: int
    headers: Message
    body: bytes


def require(condition, message):
    if not condition:
        raise SmokeFailure(message)


def parse_args():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", default="http://localhost:8080")
    parser.add_argument("--destination",
                        help=f"URL to store and verify verbatim (default: {DEFAULT_DESTINATION}). "
                             "This URL is not requested unless --check-redirect-target is set.")
    parser.add_argument("--check-redirect-target", action="store_true",
                        help="Separately GET a controlled redirect-target fixture and verify its marker; "
                             "requires an explicit --destination, e.g. http://localhost:8081/demo/.")
    parser.add_argument("--expect-source", choices=("redis", "postgres"), default="redis",
                        help="Expected source of the second lookup; use postgres with Redis stopped.")
    parser.add_argument("--expect-restricted", action="store_true",
                        help="Also check the origin allowlist (requires ALLOW_ANY_HTTP_DESTINATION=false).")
    parser.add_argument("--timeout", type=float, default=5.0,
                        help="Timeout per HTTP request in seconds (default: 5).")
    args = parser.parse_args()
    if args.check_redirect_target and args.destination is None:
        parser.error("--check-redirect-target requires --destination pointing to a controlled test fixture")
    if args.destination is None:
        args.destination = DEFAULT_DESTINATION
    if args.timeout <= 0:
        parser.error("--timeout must be greater than zero")
    for option, value in (("--base-url", args.base_url), ("--destination", args.destination)):
        try:
            parsed = urlsplit(value)
            valid = (parsed.scheme in ("http", "https") and parsed.hostname
                     and parsed.username is None and parsed.password is None)
            parsed.port  # Validate the port, if present.
        except ValueError:
            valid = False
        if not valid or any(ord(char) < 33 for char in value):
            parser.error(f"{option} must be an absolute HTTP(S) URL without credentials or whitespace")
    base = urlsplit(args.base_url)
    if base.query or base.fragment:
        parser.error("--base-url must not include a query or fragment")
    args.base_url = args.base_url.rstrip("/")
    return args


def main():
    args = parse_args()
    opener = build_opener(NoRedirect())
    run_id = "lab-smoke-" + uuid.uuid4().hex[:12]
    stage = "starting"

    def request(url, payload=None):
        headers = {"X-Request-ID": run_id, "Accept": "*/*"}
        body = None
        if payload is not None:
            body = json.dumps(payload).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = Request(url, data=body, headers=headers)
        try:
            reply = opener.open(req, timeout=args.timeout)
        except HTTPError as exc:
            # 307, 404 and 422 are expected in parts of this smoke test.
            reply = exc
        with reply:
            content = reply.read(2_000_001)
            require(len(content) <= 2_000_000, "response exceeded the smoke-test size limit")
            return Response(reply.code, reply.headers, content)

    def expect_status(response, expected):
        require(response.status == expected,
                f"expected HTTP {expected}, received HTTP {response.status}")

    def check_redirect(path, expected_source):
        response = request(args.base_url + path)
        expect_status(response, 307)
        require(response.headers.get("Location") == args.destination,
                "Location did not exactly match the configured destination")
        source = response.headers.get("X-Lookup-Source")
        require(source == expected_source,
                f"expected lookup source {expected_source}; received {source!r}")

    try:
        print(f"Smoke run: {run_id}")
        for path in ("/livez", "/readyz"):
            stage = path
            expect_status(request(args.base_url + path), 200)
        print("PASS liveness and readiness")

        stage = "front page"
        response = request(args.base_url + "/")
        expect_status(response, 200)
        require(b'id="shorten-form"' in response.body, "URL entry form was missing")
        print("PASS URL shortener front page")

        stage = "create link"
        response = request(args.base_url + "/links", {"url": args.destination})
        expect_status(response, 201)
        try:
            link = json.loads(response.body)
        except (ValueError, UnicodeDecodeError):
            raise SmokeFailure("create response was not valid JSON") from None
        require(isinstance(link, dict), "create response was not a JSON object")
        code = link.get("code")
        require(isinstance(code, str) and re.fullmatch(r"[A-Za-z0-9_-]+", code),
                "create response contained an invalid link code")
        path = "/r/" + code
        require(link.get("redirect_path") == path, "create response had an unexpected redirect_path")
        require(link.get("url") == args.destination, "stored URL did not exactly match the destination")
        print("PASS create a persisted link")

        stage = "first lookup"
        check_redirect(path, "postgres")
        print("PASS first lookup: HTTP 307, exact Location, PostgreSQL source")

        stage = "second lookup"
        check_redirect(path, args.expect_source)
        print(f"PASS second lookup: HTTP 307, exact Location, {args.expect_source} source")

        if args.check_redirect_target:
            stage = "redirect test target"
            response = request(args.destination)
            expect_status(response, 200)
            require(b"Redirect test target" in response.body, "redirect-test-target marker was missing")
            print("PASS redirect test target, checked separately")

        stage = "destination validation"
        expect_status(request(args.base_url + "/links", {"url": "javascript:alert(1)"}), 422)
        print("PASS non-HTTP destination rejected")
        if args.expect_restricted:
            stage = "destination allowlist"
            expect_status(request(args.base_url + "/links", {"url": "http://example.invalid/"}), 422)
            print("PASS unapproved destination rejected")

        stage = "unknown link"
        unknown_code = uuid.uuid4().hex[:12]
        while unknown_code == code:
            unknown_code = uuid.uuid4().hex[:12]
        expect_status(request(args.base_url + "/r/" + unknown_code), 404)
        print("PASS unknown link returns HTTP 404")

        stage = "metrics"
        response = request(args.base_url + "/metrics")
        expect_status(response, 200)
        require(re.search(rb"(?m)^url_shortener_", response.body) is not None,
                "application metrics were missing")
        print("PASS application metrics")
        print("Smoke passed. One synthetic link remains in PostgreSQL.")
        return 0
    except SmokeFailure as exc:
        print(f"FAIL {stage}: {exc}", file=sys.stderr)
    except (URLError, OSError, TimeoutError) as exc:
        # Do not dump response bodies, destination URLs or authentication details.
        print(f"FAIL {stage}: request failed ({type(exc).__name__}); check service status and logs.",
              file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main())
