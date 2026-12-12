#!/usr/bin/env bash
# The full parity gate: compares the working tree against a baseline revision
# (default HEAD) on every corpus and reports the gate numbers. It fails when a
# test that passes on the baseline fails now, when an accept corpus has a
# failure, or when `gorust check` over the cargo registry reports an error line
# the baseline did not (verify such lines with real rustc before keeping them).
#
#   G1  run-pass: uicorpus under `gorust run` and native `gorust build`, testdata native
#   G2  checker: accept corpora, cfcorpus reject, registry-wide check diff
#   G3  crate suite: testdata/crates natively vs `cargo run --release`
#
# Corpora live in ~/.cache/gorust (uicorpus, passcorpus, uicorpus2,
# cfcorpus, cfcorpus-now-compiling); the registry in ~/.cargo/registry/src.
#
# usage: scripts/parity-gate.sh [BASE_REV]
#   GATE_SKIP_REGISTRY=1  skip the registry check diff
#   GATE_J=N              parallel jobs (default: nproc)
set -uo pipefail
cd "$(dirname "$0")/.."
base_rev=${1:-HEAD}
j=${GATE_J:-$(nproc)}
corp=$HOME/.cache/gorust
reg=$HOME/.cargo/registry/src
out=$(mktemp -d /tmp/parity-gate-XXXXXX)
echo "results: $out"
fail=0

new=$out/gorust-new
old=$out/gorust-old
pc=$out/paritycheck
go build -o "$new" ./cmd/gorust && go build -o "$pc" ./cmd/paritycheck || exit 1
mkdir -p "$out/base-src"
git archive "$base_rev" | tar -x -C "$out/base-src" && (cd "$out/base-src" && go build -o "$old" ./cmd/gorust) || exit 1

# run SUITE BIN ARGS...: paritycheck summary line, failing names in $out/SUITE.BIN.txt
run() {
	local suite=$1 which=$2
	shift 2
	local bin=$new
	[ "$which" = old ] && bin=$old
	"$pc" -bin "$bin" -j "$j" -list "$out/$suite.$which.txt" "$@" | tail -1
}

# compare SUITE: tests failing now that passed on the baseline
compare() {
	local regress
	regress=$(comm -13 <(cut -f1 "$out/$1.old.txt" | sort) <(cut -f1 "$out/$1.new.txt" | sort))
	if [ -n "$regress" ]; then
		echo "  REGRESSIONS ($1, pass->fail):"
		printf '    %s\n' $regress
		fail=1
	fi
	echo "  fixed vs $base_rev: $(comm -23 <(cut -f1 "$out/$1.old.txt" | sort) <(cut -f1 "$out/$1.new.txt" | sort) | wc -l)"
}

echo "== static: gofmt, vet, go test"
if [ -n "$(gofmt -l .)" ]; then echo "  gofmt: $(gofmt -l . | tr '\n' ' ')"; fail=1; fi
go vet ./... || fail=1
go test -count=1 ./... | awk '!/no test files/' || fail=1
GORUST_PARSE_CORPUS=$reg go test -count=1 ./syntax -run TestParseCorpus | tail -1 || fail=1

echo "== G2 accept corpora"
for d in uicorpus passcorpus uicorpus2 cfcorpus-now-compiling; do
	line=$(run "accept-$d" new -check accept -dir "$corp/$d")
	echo "  $d: $line"
	case $line in
	*"fail 0, timeout 0"*) ;;
	*"fail 0, timeout "*)
		# Timeouts under -j load: re-check each one alone; it must be accepted.
		for f in $(awk -F'\t' '$2 == "timeout" {print $1}' "$out/accept-$d.new.txt"); do
			ed=$(sed -n 's|^//@ *edition: *||p' "$corp/$d/$f" | head -1)
			if timeout -s KILL 60 "$new" check ${ed:+--edition "$ed"} "$corp/$d/$f" >/dev/null 2>&1; then
				echo "    $f: timeout under load, accepted on serial retry"
			else
				echo "    $f: not accepted on serial retry"
				fail=1
			fi
		done
		;;
	*) fail=1 ;;
	esac
done

echo "== G2 reject cfcorpus"
for w in old new; do echo "  $w: $(run reject "$w" -check reject -dir "$corp/cfcorpus")"; done
compare reject

echo "== G1 run-pass uicorpus (interpreter)"
for w in old new; do echo "  $w: $(run runpass "$w" -dir "$corp/uicorpus")"; done
compare runpass

echo "== G1 run-pass uicorpus (native)"
for w in old new; do echo "  $w: $(run native-ui "$w" -native -dir "$corp/uicorpus" -build-timeout 60s)"; done
compare native-ui

echo "== G1 testdata (native)"
for w in old new; do echo "  $w: $(run native-td "$w" -native -r -dir testdata -build-timeout 60s)"; done
compare native-td

echo "== G3 crate suite (native, release)"
for w in old new; do echo "  $w: $(run crates "$w" -native -dir testdata/crates -timeout 30s -build-timeout 900s -j $((j / 2 > 0 ? j / 2 : 1)))"; done
compare crates

if [ -z "${GATE_SKIP_REGISTRY:-}" ]; then
	echo "== G2 registry check diff"
	# check_all BIN: `gorust check` every registry .rs file with its crate's
	# edition; prints sorted "file: error..." lines. Each xargs batch writes
	# its own file: parallel writers sharing one pipe split long lines.
	check_all() {
		local parts
		parts=$(mktemp -d)
		find "$reg" -name '*.rs' -print0 | xargs -0 -P "$j" -n 64 bash -c '
			bin=$0 parts=$1
			shift
			exec >"$(mktemp -p "$parts")"
			for f; do
				d=$(dirname "$f")
				while [ ! -f "$d/Cargo.toml" ] && [ "$d" != / ]; do d=$(dirname "$d"); done
				ed=$(sed -n "s/^edition *= *\"\([0-9]*\)\".*/\1/p" "$d/Cargo.toml" | head -1)
				timeout -s KILL 30 "$bin" check --edition "${ed:-2015}" "$f" 2>&1 | sed -n "s|^error|$f: error|p"
			done' "$1" "$parts"
		find "$parts" -type f -exec cat {} + | sort
		rm -rf "$parts"
	}
	check_all "$old" >"$out/registry.old.txt"
	check_all "$new" >"$out/registry.new.txt"
	added=$(comm -13 "$out/registry.old.txt" "$out/registry.new.txt")
	echo "  error lines: old $(wc -l <"$out/registry.old.txt"), new $(wc -l <"$out/registry.new.txt"), new-only $(printf '%s' "$added" | grep -c . || true)"
	if [ -n "$added" ]; then
		printf '%s\n' "$added" | head -20 | sed 's/^/    /'
		fail=1
	fi
fi

echo "== $([ $fail = 0 ] && echo PASS || echo FAIL) (results in $out)"
exit $fail
