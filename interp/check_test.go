package interp

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TechDufus/go-rust/syntax"
)

// checkErrLine matches an error the checker reports: `error[E0308]: ...
// (at 3:9)`, `error: ... (at 3:9)` (no code), or a syntax error
// `error: file.rs:3:9: ...`.
var checkErrLine = regexp.MustCompile(`^error(?:\[(E\d+)\])?: (?:.* \(at (\d+:\d+)\)$|.*?\.rs:(\d+:\d+): )`)

// TestCheckFail runs the static checker on every testdata/check_fail/*.rs
// program and requires exactly the errors rustc reports, by position and
// code, as recorded in <name>.errors (scripts/gen-check-expected.sh).
func TestCheckFail(t *testing.T) {
	files, _ := filepath.Glob("../testdata/check_fail/*.rs")
	if len(files) == 0 {
		t.Skip("no check_fail programs")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			exp, err := os.ReadFile(strings.TrimSuffix(f, ".rs") + ".errors")
			if err != nil {
				t.Fatalf("%v (run scripts/gen-check-expected.sh)", err)
			}
			ed, ok := syntax.HeaderEdition(string(src))
			if !ok {
				ed = syntax.Edition2021
			}
			var out bytes.Buffer
			if code := Check(f, string(src), ed, &out); code != 1 {
				t.Fatalf("exit code %d, want 1; output:\n%s", code, out.String())
			}
			var got []string
			for _, line := range strings.Split(out.String(), "\n") {
				m := checkErrLine.FindStringSubmatch(line)
				if m == nil {
					continue
				}
				code, pos := m[1], m[2]+m[3]
				if code == "" {
					code = "-"
				}
				if e := pos + " " + code; !slices.Contains(got, e) {
					got = append(got, e)
				}
			}
			var want []string
			for _, line := range strings.Split(string(exp), "\n") {
				if line = strings.TrimSpace(line); line != "" {
					want = append(want, line)
				}
			}
			for _, w := range want {
				if !slices.Contains(got, w) {
					t.Errorf("missing %s; output:\n%s", w, out.String())
				}
			}
			for _, g := range got {
				if !slices.Contains(want, g) {
					t.Errorf("unexpected %s (rustc does not report it); output:\n%s", g, out.String())
				}
			}
		})
	}
}
