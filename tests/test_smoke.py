from contextlib import redirect_stderr, redirect_stdout
from email.message import Message
from io import BytesIO, StringIO
import json
import unittest
from unittest.mock import patch
from urllib.parse import urlsplit
from urllib.request import BaseHandler, build_opener
from urllib.response import addinfourl

from scripts import smoke


class FixtureTransport(BaseHandler):
    """Serve HTTP responses in memory while retaining urllib's redirect handling."""

    handler_order = 100

    def __init__(self, second_source="redis", location_override=None):
        self.urls = []
        self.destination = None
        self.lookups = 0
        self.second_source = second_source
        self.location_override = location_override
        self.rejected_urls = []

    def http_open(self, request):
        url = request.full_url
        self.urls.append(url)
        headers = Message()
        status, body = 200, b""
        if url == self.destination:
            body = b"<h1>Redirect test target</h1>"
        else:
            parsed = urlsplit(url)
            if (parsed.scheme, parsed.netloc) != ("http", "localhost:8080"):
                raise AssertionError(f"Unexpected request outside the app: {url}")
            path = parsed.path
            if path in ("/livez", "/readyz"):
                pass
            elif path == "/":
                body = b'<form id="shorten-form"></form>'
            elif path == "/links":
                destination = json.loads(request.data)["url"]
                if destination in ("javascript:alert(1)", "http://example.invalid/"):
                    self.rejected_urls.append(destination)
                    status = 422
                else:
                    self.destination = destination
                    status = 201
                    body = json.dumps({"code": "abc123", "redirect_path": "/r/abc123",
                                       "url": destination}).encode("utf-8")
            elif path == "/r/abc123":
                self.lookups += 1
                status = 307
                headers["Location"] = self.location_override or self.destination
                headers["X-Lookup-Source"] = "postgres" if self.lookups == 1 else self.second_source
            elif path.startswith("/r/"):
                status = 404
            elif path == "/metrics":
                body = b"url_shortener_requests_total 1\n"
            else:
                raise AssertionError(f"Unexpected app request: {url}")
        response = addinfourl(BytesIO(body), headers, url, status)
        response.msg = "test response"
        return response

    https_open = http_open


class SmokeTests(unittest.TestCase):
    def run_smoke(self, *arguments, transport=None):
        transport = transport or FixtureTransport()
        output, errors = StringIO(), StringIO()
        # Use the real handler chain, including the script's NoRedirect handler.
        # Only transport is replaced; this never opens a network connection.
        def local_opener(*handlers):
            return build_opener(*handlers, transport)

        with patch("sys.argv", ["smoke.py", *arguments]), \
                patch.object(smoke, "build_opener", side_effect=local_opener), \
                redirect_stdout(output), redirect_stderr(errors):
            result = smoke.main()
        return result, transport, output.getvalue(), errors.getvalue()

    def test_core_smoke_checks_contract_without_requesting_destination(self):
        result, transport, output, errors = self.run_smoke()
        self.assertEqual(result, 0, errors)
        self.assertEqual(transport.destination, smoke.DEFAULT_DESTINATION)
        self.assertEqual(transport.lookups, 2)
        self.assertNotIn(transport.destination, transport.urls)
        self.assertTrue(all(url.startswith("http://localhost:8080/") for url in transport.urls))
        self.assertIn("PASS second lookup: HTTP 307, exact Location, redis source", output)

    def test_explicit_target_check_requests_fixture_once_and_separately(self):
        target = "http://localhost:8081/demo/"
        result, transport, output, errors = self.run_smoke(
            "--destination", target, "--check-redirect-target")
        self.assertEqual(result, 0, errors)
        self.assertEqual(transport.urls.count(target), 1)
        self.assertGreater(transport.urls.index(target),
                           max(index for index, url in enumerate(transport.urls)
                               if url.endswith("/r/abc123")))
        self.assertIn("PASS redirect test target, checked separately", output)

    def test_target_check_requires_explicit_destination_before_requests(self):
        with patch("sys.argv", ["smoke.py", "--check-redirect-target"]), \
                patch.object(smoke, "build_opener") as opener, \
                redirect_stderr(StringIO()) as errors, self.assertRaises(SystemExit) as raised:
            smoke.main()
        self.assertEqual(raised.exception.code, 2)
        self.assertIn("requires --destination", errors.getvalue())
        opener.assert_not_called()

    def test_restricted_and_postgres_options_do_not_require_target_server(self):
        result, transport, _, errors = self.run_smoke(
            "--destination", "http://localhost:8081/demo/", "--expect-restricted",
            "--expect-source", "postgres", transport=FixtureTransport(second_source="postgres"))
        self.assertEqual(result, 0, errors)
        self.assertNotIn(transport.destination, transport.urls)
        self.assertIn("http://example.invalid/", transport.rejected_urls)

    def test_changed_location_fails_without_following_it(self):
        result, transport, _, errors = self.run_smoke(
            transport=FixtureTransport(location_override="https://wrong.example/"))
        self.assertEqual(result, 1)
        self.assertIn("Location did not exactly match", errors)
        self.assertNotIn("https://wrong.example/", transport.urls)


if __name__ == "__main__":
    unittest.main()
