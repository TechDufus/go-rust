#!/usr/bin/env bash
# Records cargo's behaviour for the crate parity suite: runs each
# testdata/crates/NAME project with `cargo run --release --offline` (versions
# pinned by its Cargo.lock) and writes NAME/expected.stdout and
# NAME/expected.exit. Build products go to a temporary target directory.
# `go run ./cmd/paritycheck -native -dir testdata/crates` compares gorust.
#
# usage: scripts/gen-crate-expected.sh [testdata/crates/NAME ...]   (default: all)
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

dirs=("$@")
if [ ${#dirs[@]} -eq 0 ]; then
	mapfile -t dirs < <(find testdata/crates -mindepth 2 -maxdepth 2 -name Cargo.toml -printf '%h\n' | sort)
fi

for d in "${dirs[@]}"; do
	d="${d%/}"
	if ! CARGO_TARGET_DIR="$tmp/target" cargo build --quiet --release --offline --manifest-path "$d/Cargo.toml" 2>"$tmp/err"; then
		echo "BUILD ERROR: $d" >&2
		cat "$tmp/err" >&2
		continue
	fi
	set +e
	CARGO_TARGET_DIR="$tmp/target" timeout 60 cargo run --quiet --release --offline --manifest-path "$d/Cargo.toml" \
		</dev/null >"$d/expected.stdout" 2>/dev/null
	code=$?
	set -e
	echo "$code" >"$d/expected.exit"
done
