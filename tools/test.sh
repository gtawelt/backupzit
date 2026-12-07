#!/usr/bin/env bash
# Runs the BackupZit test suite reliably on a developer machine or in a container.
#
# The server tests start an embedded PostgreSQL, and PostgreSQL's initdb refuses
# to run as root. When this script runs as root (typical in containers and cloud
# sandboxes) it still compiles the tests as root but executes every test binary
# as an unprivileged user via `go test -exec`.
#
# Usage: tools/test.sh [go test arguments...]   (default: ./...)
#   BZT_TEST_USER   unprivileged user to run tests as (default: bzttest, created if missing)
#   BZT_TEST_HOME   its home, holds the cached PostgreSQL (default: /var/tmp/bzttest-home)
set -euo pipefail
cd "$(dirname "$0")/.."

if [ "$(id -u)" -ne 0 ]; then
  exec go test -count=1 -timeout 50m "${@:-./...}"
fi

user="${BZT_TEST_USER:-bzttest}"
home="${BZT_TEST_HOME:-/var/tmp/bzttest-home}"
if ! id "$user" >/dev/null 2>&1; then
  useradd --system --no-create-home --shell /usr/sbin/nologin "$user"
fi
mkdir -p "$home/tmp" "$home/bin"
chmod 755 "$home" "$home/bin"
chown -R "$user" "$home"

# The module (testdata, relative paths) must be readable by the test user.
if ! setpriv --reuid="$user" --regid="$user" --clear-groups test -r "$PWD/go.mod"; then
  echo "tools/test.sh: $PWD is not readable by '$user'; move the checkout or set BZT_TEST_USER" >&2
  exit 1
fi

wrapper="$(mktemp)"
trap 'rm -f "$wrapper"' EXIT
# go build dirs are mode 0700, so the wrapper copies each test binary to a place
# the test user can execute it from.
cat >"$wrapper" <<WRAP
#!/bin/sh
bin="\$1"; shift
dst="\$(mktemp -p "$home/bin" XXXXXX)"
cp "\$bin" "\$dst" && chmod 755 "\$dst"
trap 'rm -f "\$dst"' EXIT
setpriv --reuid=$user --regid=$user --clear-groups \\
  env HOME="$home" TMPDIR="$home/tmp" "\$dst" "\$@"
WRAP
chmod 755 "$wrapper"
echo "tools/test.sh: running as root, executing test binaries as '$user'" >&2
go test -count=1 -timeout 50m -exec "$wrapper" "${@:-./...}"
