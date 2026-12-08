#!/usr/bin/env bash
# Records rustc's behaviour for Rust test programs: compiles each .rs with
# rustc (debug build, edition 2021 unless an `//@ edition: N` header says
# otherwise), runs it, and writes <name>.stdout and
# <name>.exit next to it. Programs that read stdin get <name>.stdin piped in.
#
# usage: scripts/gen-expected.sh [file.rs ...]   (default: all of testdata/ but check_fail and crates)
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

files=("$@")
if [ ${#files[@]} -eq 0 ]; then
	mapfile -t files < <(find testdata -name '*.rs' -not -path 'testdata/check_fail/*' -not -path 'testdata/crates/*' | sort)
fi

for f in "${files[@]}"; do
	base="${f%.rs}"
	edition=$(sed -n 's|^//@ *edition: *\([0-9]\{4\}\).*|\1|p' "$f" | head -1)
	if ! rustc --edition "${edition:-2021}" -A warnings -o "$tmp/prog" "$f" 2>"$tmp/err"; then
		echo "COMPILE ERROR: $f" >&2
		cat "$tmp/err" >&2
		continue
	fi
	stdin=/dev/null
	[ -f "$base.stdin" ] && stdin="$base.stdin"
	set +e
	timeout 20 "$tmp/prog" <"$stdin" >"$base.stdout" 2>/dev/null
	code=$?
	set -e
	echo "$code" >"$base.exit"
done
