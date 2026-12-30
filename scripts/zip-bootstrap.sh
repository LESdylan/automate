#!/usr/bin/env bash
set -euo pipefail

if [[ "$#" -ne 2 ]]; then
  printf 'usage: %s <binary> <zip>\n' "${BASH_SOURCE[0]}" >&2
  exit 2
fi

binary="$1"
archive="$2"

python3 - "$binary" "$archive" <<'PY'
import os
import sys
import zipfile

binary, archive = sys.argv[1], sys.argv[2]
limit = 50 * 1000 * 1000
with open(binary, "rb") as payload:
    data = payload.read()
info = zipfile.ZipInfo("bootstrap", date_time=(1980, 1, 1, 0, 0, 0))
info.compress_type = zipfile.ZIP_DEFLATED
info.create_system = 3
info.external_attr = 0o755 << 16
with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED) as out:
    out.writestr(info, data)
size = os.path.getsize(archive)
if size > limit:
    os.remove(archive)
    sys.stderr.write("bootstrap.zip is %d bytes, above the %d byte zip limit\n" % (size, limit))
    sys.exit(1)
sys.stdout.write("bootstrap.zip %d bytes\n" % size)
PY
