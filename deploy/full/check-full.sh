#!/bin/sh
# A read-only local check, independent of the enrollment directory.
set -eu
[ "$#" -eq 2 ] || { echo 'Usage: check-full.sh EXPECTED_NODE_ID EXPECTED_TAILNET_ID' >&2; exit 2; }
here=$(CDPATH='' cd -P -- "$(dirname -- "$0")" && pwd)
exec "$here/bin/observer-agent-full" full-inspect "$1" "$2"
