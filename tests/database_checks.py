"""Storage checks run only in the disposable acceptance project, before Redis starts."""

import subprocess


def sql(stack, statement):
    result = stack.compose(
        "exec", "-T", "postgres", "psql", "-XqAt", "-v", "ON_ERROR_STOP=1",
        "-U", "postgres", "-d", "url_shortener", "-c", statement,
        stdout=subprocess.PIPE, timeout=15,
    )
    return result.stdout.strip()


def migrate(stack, expected_error=None):
    try:
        stack.compose("run", "--rm", "--no-deps", "--pull", "never", "migrate",
                      stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=40)
    except subprocess.CalledProcessError as exc:
        if expected_error is None or expected_error not in exc.stdout:
            raise AssertionError("unexpected migration failure") from exc
    else:
        if expected_error is not None:
            raise AssertionError("migration accepted an incompatible table")


def check_unready(stack):
    stack.request("/livez")
    stack.request("/readyz", 503)


def check_database(stack):
    original = stack.create()
    migrate(stack)
    stack.request("/readyz")
    stack.lookup(original, "postgres")
    before = sql(stack, "SELECT count(*) FROM public.links")
    for _ in range(3):
        stack.request("/readyz")
    if sql(stack, "SELECT count(*) FROM public.links") != before:
        raise AssertionError("readiness changed the number of links")
    print("PASS compatible migration preserves links and probes leave row count unchanged", flush=True)

    for privilege in ("INSERT", "SELECT"):
        sql(stack, f"REVOKE {privilege} ON public.links FROM url_app")
        check_unready(stack)
        if privilege == "INSERT":
            stack.request("/links", 503, create=True)
            stack.lookup(original, "postgres")
        sql(stack, f"GRANT {privilege} ON public.links TO url_app")
        stack.request("/readyz")
    stack.create()
    print("PASS readiness tracks both grants and recovers without a restart", flush=True)

    # Role defaults apply to new sessions. Recycle the connection pool.
    sql(stack, "ALTER ROLE url_app SET default_transaction_read_only = on")
    stack.compose("restart", "--no-deps", "api")
    stack.connect(expected_ready=503)
    stack.request("/livez")
    stack.request("/links", 503, create=True)
    stack.lookup(original, "postgres")
    sql(stack, "ALTER ROLE url_app RESET default_transaction_read_only")
    stack.compose("restart", "--no-deps", "api")
    stack.connect()
    stack.create()
    print("PASS read-only session rejected and writable session restored", flush=True)

    # Test the same table name with an unrelated layout and a populated row.
    sql(stack, """
        ALTER TABLE public.links RENAME TO saved_links;
        CREATE TABLE public.links (code text PRIMARY KEY, destination text NOT NULL);
        INSERT INTO public.links VALUES ('old-link', 'https://example.com/legacy');
        GRANT SELECT, INSERT ON public.links TO url_app;
    """)
    check_unready(stack)
    sql(stack, "REVOKE INSERT ON public.links FROM url_app")
    migrate(stack, "incompatible public.links columns")
    preserved = sql(stack, """
        SELECT NOT has_table_privilege('url_app', 'public.links', 'INSERT')
          AND destination = 'https://example.com/legacy'
        FROM public.links WHERE code = 'old-link'
    """)
    if preserved != "t":
        raise AssertionError("failed migration changed the original grant or row")
    sql(stack, """
        ALTER TABLE public.links RENAME TO unrelated_links;
        ALTER TABLE public.saved_links RENAME TO links;
    """)
    stack.request("/readyz")
    stack.lookup(original, "postgres")
    print("PASS incompatible table rejected, original row and grants preserved", flush=True)

    for change, repair, cause in (
        ("DROP CONSTRAINT links_pkey", "ADD PRIMARY KEY (code)", "key"),
        ("ALTER COLUMN created_at DROP DEFAULT", "ALTER COLUMN created_at SET DEFAULT now()", "columns"),
        ("ADD COLUMN required text NOT NULL DEFAULT 'x'; ALTER TABLE public.links ALTER COLUMN required DROP DEFAULT",
         "DROP COLUMN required", "columns"),
    ):
        sql(stack, f"ALTER TABLE public.links {change}")
        check_unready(stack)
        migrate(stack, f"incompatible public.links {cause}")
        sql(stack, f"ALTER TABLE public.links {repair}")
        stack.request("/readyz")
    stack.lookup(original, "postgres")
    stack.create()
    print("PASS database key, timestamp default and required-column drift detected", flush=True)
