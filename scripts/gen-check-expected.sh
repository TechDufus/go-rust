#!/usr/bin/env bash
# Records rustc's errors for the compile-fail programs of testdata/check_fail:
# checks each .rs with rustc (edition 2021 unless an `//@ edition: N` header
# says otherwise) and writes <name>.errors next to it, one error per line as
# `LINE:COL CODE` (`-` for errors without a code), sorted by position.
# TestCheckFail requires gorust to report exactly these.
#
# usage: scripts/gen-check-expected.sh [file.rs ...]   (default: all of testdata/check_fail)
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

files=("$@")
if [ ${#files[@]} -eq 0 ]; then
	mapfile -t files < <(find testdata/check_fail -name '*.rs' | sort)
fi

for f in "${files[@]}"; do
	edition=$(sed -n 's|^//@ *edition: *\([0-9]\{4\}\).*|\1|p' "$f" | head -1)
	if rustc --edition "${edition:-2021}" --error-format=short -A warnings -o "$tmp/prog" "$f" 2>"$tmp/err"; then
		echo "NOT REJECTED: $f" >&2
		continue
	fi
	# Only errors located in the file itself (not in std sources).
	grep -F "$f:" "$tmp/err" |
		sed -nE 's|^[^:]+:([0-9]+:[0-9]+): error(\[(E[0-9]+)\])?.*|\1 \3|p' |
		sed 's/ $/ -/' |
		sort -u -t: -k1,1n -k2,2n >"${f%.rs}.errors"
done
