package syntax

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var manifestEdition = regexp.MustCompile(`(?m)^edition\s*=\s*"(\d{4})"`)

// crateEdition returns the edition of the crate holding file f: that of
// the nearest Cargo.toml above it, 2015 (Cargo's default) when the
// manifest names none. cache maps directories to editions.
func crateEdition(f string, cache map[string]Edition) Edition {
	var dirs []string
	ed := Edition2015
	for dir := filepath.Dir(f); ; dir = filepath.Dir(dir) {
		if e, ok := cache[dir]; ok {
			ed = e
			break
		}
		dirs = append(dirs, dir)
		if data, err := os.ReadFile(filepath.Join(dir, "Cargo.toml")); err == nil {
			if m := manifestEdition.FindSubmatch(data); m != nil {
				n, _ := strconv.Atoi(string(m[1]))
				ed = Edition(n)
			}
			break
		}
		if parent := filepath.Dir(dir); parent == dir {
			break
		}
	}
	for _, d := range dirs {
		cache[d] = ed
	}
	return ed
}

// TestParseCorpus parses every .rs file under $GORUST_PARSE_CORPUS, in its
// crate's edition, and reports the files that fail. Files rustc itself
// rejects are not expected in a crates.io registry checkout.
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
	editions := map[string]Edition{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if _, err := ParseFile(f, string(src), crateEdition(f, editions)); err != nil {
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
