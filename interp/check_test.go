package interp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TechDufus/go-rust/syntax"
)

// TestCheckFail runs the static checker on every testdata/check_fail/*.rs
// program. Each declares the rustc error codes it must produce on its
// first line: `//~ E0308 E0425`.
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
			for _, c := range strings.Fields(codes) {
				if !strings.Contains(out.String(), "error["+c+"]") {
					t.Errorf("missing %s; output:\n%s", c, out.String())
				}
			}
		})
	}
}
