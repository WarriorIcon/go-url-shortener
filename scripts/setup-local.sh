#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
python3 - <<'PY'
import os
from pathlib import Path
import secrets

os.umask(0o077)
directory = Path(os.environ.get("SECRETS_DIR") or ".secrets")
directory.mkdir(mode=0o700, exist_ok=True)
if directory.is_symlink() or directory.stat().st_mode & 0o077:
    raise SystemExit("Use a private credentials directory with mode 0700")
for name in ("postgres_password", "app_password"):
    path = directory / name
    if path.is_symlink():
        raise SystemExit("Refusing a symlinked password file")
    if not path.exists():
        with path.open("x") as handle:
            handle.write(secrets.token_hex(32) + "\n")
        # Bind-mounted secrets must be readable by the non-root container UID.
        # Only the owner can traverse the enclosing directory on the host.
        path.chmod(0o444)
PY
