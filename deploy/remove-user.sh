#!/usr/bin/env bash
# Removes a Dex login. Usage: ./remove-user.sh jane.doe@example.org
# The gateway keeps the user's record (agents, grants, audit); suspend their agents in the console if needed.
set -euo pipefail
cd "$(dirname "$0")"
email=${1:?usage: ./remove-user.sh <email>}
python3 - "$email" <<'PY'
import sys
email = sys.argv[1].lower()
lines = open("dex.yaml").read().split("\n")
out, i, found = [], 0, False
while i < len(lines):
    if lines[i].strip().lower() == f'- email: "{email}"':
        found = True
        i += 1
        while i < len(lines) and lines[i].startswith("    "):
            i += 1
        continue
    out.append(lines[i]); i += 1
if not found:
    sys.exit(f"{email} not found")
open("dex.yaml", "w").write("\n".join(out))
PY
docker compose restart dex >/dev/null 2>&1
echo "removed $email"
