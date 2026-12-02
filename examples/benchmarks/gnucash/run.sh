#!/usr/bin/env bash
set -eu
# Run from a directory containing these scripts and statement.ofx.
# An existing book must be preserved. Copy the four source/fixture files to a
# fresh directory for each new execution. Each execution tests two imports.
test ! -e january.gnucash || { echo "Use a fresh directory to preserve january.gnucash" >&2; exit 1; }
if test -f env.sh && test -d root/usr; then
    . ./env.sh
    cc -I"$GNCROOT/include" parse-ofx.c -L"$lib" -Wl,-rpath-link,"$GNCROOT/lib" -lofx -o parse-ofx
    "$GNCROOT/bin/gnucash-cli" --version
else
    export LD_LIBRARY_PATH="/usr/lib/x86_64-linux-gnu/gnucash/gnucash:/usr/lib/x86_64-linux-gnu/gnucash"
    cc parse-ofx.c -lofx -o parse-ofx
    gnucash-cli --version
fi
/usr/bin/python3 -u ledger.py
