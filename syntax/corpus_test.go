package syntax

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestParseCorpus parses every .rs file under $GORUST_PARSE_CORPUS and
// reports the files that fail. Files rustc itself rejects are not expected
// in a crates.io registry checkout.
func TestParseCorpus(t *testing.T) {
	root := os.Getenv("GORUST_PARSE_CORPUS")
	if root == "" {
		t.Skip("GORUST_PARSE_CORPUS not set")
	}
	var files []string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".rs") {
			files = append(files, path)
		}
		return nil
	})
	sort.Strings(files)
	failures := map[string]int{}
	var failed []string
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if _, err := ParseFile(f, string(src), Edition2021); err != nil {
			failed = append(failed, err.Error())
			msg := err.(*Error).Msg
			failures[msg]++
		}
	}
	type kv struct {
		k string
		v int
	}
	var kvs []kv
	for k, v := range failures {
		kvs = append(kvs, kv{k, v})
	}
	sort.Slice(kvs, func(i, j int) bool { return kvs[i].v > kvs[j].v })
	for i, e := range kvs {
		if i >= 40 {
			break
		}
		t.Logf("%5d  %s", e.v, e.k)
	}
	limit := len(failed)
	if limit > 60 {
		limit = 60
	}
	for _, f := range failed[:limit] {
		t.Log(f)
	}
	t.Logf("parsed %d/%d files", len(files)-len(failed), len(files))
	if len(failed) > 0 {
		t.Fail()
	}
}
