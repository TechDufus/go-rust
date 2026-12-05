package interp

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/TechDufus/go-rust/syntax"
)

// TestPrograms runs every testdata/**/*.rs program and compares stdout and
// the exit code with the behaviour recorded from rustc
// (scripts/gen-expected.sh).
func TestPrograms(t *testing.T) {
	var files []string
	filepath.WalkDir("../testdata", func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".rs") {
			files = append(files, path)
		}
		return nil
	})
	if len(files) == 0 {
		t.Skip("no test programs")
	}
	for _, f := range files {
		base := strings.TrimSuffix(f, ".rs")
		want, err := os.ReadFile(base + ".stdout")
		if err != nil {
			continue // expected output not recorded
		}
		name, _ := filepath.Rel("../testdata", f)
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			wantCode := 0
			if b, err := os.ReadFile(base + ".exit"); err == nil {
				wantCode, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			}
			var stdin []byte
			if b, err := os.ReadFile(base + ".stdin"); err == nil {
				stdin = b
			}
			var out, errOut bytes.Buffer
			ed, ok := syntax.HeaderEdition(string(src))
			if !ok {
				ed = syntax.Edition2021
			}
			code := Run(f, string(src), ed, nil, bytes.NewReader(stdin), &out, &errOut)
			if out.String() != string(want) {
				t.Errorf("stdout mismatch\n--- got ---\n%s\n--- want ---\n%s\n--- stderr ---\n%s", out.String(), want, errOut.String())
			}
			if code != wantCode {
				t.Errorf("exit code %d, want %d\nstderr: %s", code, wantCode, errOut.String())
			}
		})
	}
}
