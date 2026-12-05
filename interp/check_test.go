package interp

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/TechDufus/go-rust/syntax"
)

// TestCheckFail runs the static checker on every testdata/check_fail/*.rs
// program. Each declares, on its first line, exactly the rustc error codes
// the checker must report: `//~ E0308 E0425`.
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
			first, _, _ := strings.Cut(string(src), "\n")
			codes, ok := strings.CutPrefix(first, "//~ ")
			if !ok {
				t.Fatalf("first line must list the expected codes: //~ E0308 ...")
			}
			var out bytes.Buffer
			if code := Check(f, string(src), syntax.Edition2021, &out); code != 1 {
				t.Fatalf("exit code %d, want 1; output:\n%s", code, out.String())
			}
			want := map[string]bool{}
			for _, c := range strings.Fields(codes) {
				if n, ok := strings.CutPrefix(c, "noncode:"); ok {
					// rustc errors without a code (lints, region errors)
					got := strings.Count("\n"+out.String(), "\nerror: ")
					if strconv.Itoa(got) != n {
						t.Errorf("%d code-less errors, want %s; output:\n%s", got, n, out.String())
					}
					continue
				}
				want[c] = true
				if !strings.Contains(out.String(), "error["+c+"]") {
					t.Errorf("missing %s; output:\n%s", c, out.String())
				}
			}
			for _, m := range regexp.MustCompile(`error\[(E\d+)\]`).FindAllStringSubmatch(out.String(), -1) {
				if !want[m[1]] {
					t.Errorf("unexpected %s (rustc does not report it); output:\n%s", m[1], out.String())
				}
			}
		})
	}
}
