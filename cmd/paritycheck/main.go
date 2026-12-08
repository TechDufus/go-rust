// Command paritycheck runs a directory of Rust programs through gorust and
// compares stdout and exit codes with outputs recorded from rustc
// (<name>.stdout / <name>.exit next to each <name>.rs).
//
//	go build -o bin/gorust ./cmd/gorust
//	go run ./cmd/paritycheck -dir ~/.cache/gorust/uicorpus
//	go run ./cmd/paritycheck -native -r -dir testdata   # native `gorust build` + run
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TechDufus/go-rust/syntax"
)

type result struct {
	name   string
	status string // pass, fail, timeout
	reason string
}

func main() {
	dir := flag.String("dir", "", "directory of .rs programs with recorded outputs")
	bin := flag.String("bin", "bin/gorust", "gorust binary")
	jobs := flag.Int("j", 8, "parallel jobs")
	timeout := flag.Duration("timeout", 10*time.Second, "per-program timeout")
	list := flag.String("list", "", "write failing program names to this file")
	verbose := flag.Bool("v", false, "print every failure")
	checkMode := flag.String("check", "", "static-check mode instead of running: accept (gorust check must succeed) or reject (it must report an error)")
	exclude := flag.String("exclude", "scripts/runpass-exclude.txt", "run mode: file listing test names (one per line, # comments) whose recorded rustc output cannot be a target")
	native := flag.Bool("native", false, "run mode: compile with `gorust build` and run the binary instead of `gorust run`")
	buildTimeout := flag.Duration("build-timeout", 60*time.Second, "native mode: per-program build timeout")
	recursive := flag.Bool("r", false, "find programs in subdirectories too (skipping check_fail/ and crates/)")
	flag.Parse()
	if *dir == "" {
		flag.Usage()
		os.Exit(2)
	}
	if abs, err := filepath.Abs(*bin); err == nil {
		*bin = abs
	}
	if abs, err := filepath.Abs(*dir); err == nil {
		*dir = abs
	}
	files := findPrograms(*dir, *recursive)
	tests := files
	if *checkMode == "" {
		skip := excluded(*exclude)
		files = slices.DeleteFunc(files, func(f string) bool { return skip[testName(f)] })
		if n := len(tests) - len(files); n > 0 {
			fmt.Printf("excluded %d (see %s)\n", n, *exclude)
		}
	}
	sort.Strings(files)
	var tmp string
	if *native {
		var err error
		if tmp, err = os.MkdirTemp("", "paritycheck-"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		defer os.RemoveAll(tmp)
	}
	work := make(chan string)
	results := make(chan result)
	var wg sync.WaitGroup
	for range *jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range work {
				if *checkMode != "" {
					results <- checkStatic(*bin, f, *checkMode, *timeout)
				} else {
					results <- check(*bin, f, *timeout, tmp, *buildTimeout)
				}
			}
		}()
	}
	go func() {
		for _, f := range files {
			work <- f
		}
		close(work)
		wg.Wait()
		close(results)
	}()
	counts := map[string]int{}
	reasons := map[string]int{}
	var failed []result
	for r := range results {
		counts[r.status]++
		if r.status != "pass" {
			failed = append(failed, r)
			reasons[r.reason]++
		}
	}
	sort.Slice(failed, func(i, j int) bool { return failed[i].name < failed[j].name })
	type kv struct {
		k string
		v int
	}
	var top []kv
	for k, v := range reasons {
		top = append(top, kv{k, v})
	}
	sort.Slice(top, func(i, j int) bool { return top[i].v > top[j].v || top[i].v == top[j].v && top[i].k < top[j].k })
	for i, e := range top {
		if i >= 60 {
			break
		}
		fmt.Printf("%5d  %s\n", e.v, e.k)
	}
	if *verbose {
		for _, r := range failed {
			fmt.Printf("%s: %s %s\n", r.name, r.status, r.reason)
		}
	}
	if *list != "" {
		var sb strings.Builder
		for _, r := range failed {
			fmt.Fprintf(&sb, "%s\t%s\t%s\n", r.name, r.status, r.reason)
		}
		os.WriteFile(*list, []byte(sb.String()), 0o644)
	}
	total := len(files)
	fmt.Printf("pass %d / %d (%.1f%%), fail %d, timeout %d\n", counts["pass"], total,
		100*float64(counts["pass"])/float64(max(total, 1)), counts["fail"], counts["timeout"])
}

// findPrograms lists the test programs of dir. A test that needs other files
// (out-of-line modules, include!) is a directory NAME.rs/ holding the test as
// main.rs; a cargo project is a directory NAME/ holding Cargo.toml. recursive
// also descends into plain subdirectories, except check_fail/ (compile-fail
// tests) and crates/ (cargo projects, run with -dir testdata/crates).
func findPrograms(dir string, recursive bool) []string {
	var out []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		switch {
		case strings.HasSuffix(e.Name(), ".rs") && e.IsDir():
			out = append(out, filepath.Join(p, "main.rs"))
		case strings.HasSuffix(e.Name(), ".rs"):
			out = append(out, p)
		case e.IsDir() && fileExists(filepath.Join(p, "Cargo.toml")):
			out = append(out, filepath.Join(p, "Cargo.toml"))
		case e.IsDir() && recursive && e.Name() != "check_fail" && e.Name() != "crates":
			out = append(out, findPrograms(p, true)...)
		}
	}
	return out
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// runGroup runs cmd in its own process group; when its context expires the
// whole group is killed, so compilers it spawned (cc, cc1) die with it.
func runGroup(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

// excluded reads the test names listed in path (a missing file lists none).
func excluded(path string) map[string]bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		if name := strings.TrimSpace(line); name != "" {
			out[name] = true
		}
	}
	return out
}

// checkStatic runs `gorust check` on file. In accept mode it must succeed;
// in reject mode (rustc compile-fail tests) it must report an error.
func checkStatic(bin, file, mode string, timeout time.Duration) result {
	name := testName(file)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	args := []string{"check"}
	if src, err := os.ReadFile(file); err == nil {
		if ed, ok := syntax.HeaderEdition(string(src)); ok {
			args = append(args, "--edition", strconv.Itoa(int(ed)))
		}
	}
	cmd := exec.CommandContext(ctx, bin, append(args, file)...)
	cmd.Dir = filepath.Dir(file)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	runErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return result{name: name, status: "timeout", reason: "timeout"}
	}
	rejected := runErr != nil
	if strings.Contains(errOut.String(), "goroutine ") {
		// A crash of gorust itself is never a correct rejection.
		return result{name: name, status: "fail", reason: "crash: " + firstErrorLine(errOut.String())}
	}
	codes, _ := os.ReadFile(strings.TrimSuffix(file, ".rs") + ".errors")
	if mode == "reject" && rejected {
		// A rejection counts only when it carries one of rustc's error
		// codes (tests whose rustc errors have no code accept any error).
		want := strings.Fields(string(codes))
		if len(want) == 0 || want[0] == "noncode" {
			return result{name: name, status: "pass"}
		}
		for _, c := range want {
			if strings.Contains(errOut.String(), "error["+c+"]") {
				return result{name: name, status: "pass"}
			}
		}
		return result{name: name, status: "fail", reason: "wrong code (rustc: " + strings.TrimSpace(string(codes)) + "): " + firstErrorLine(errOut.String())}
	}
	if rejected == (mode == "reject") {
		return result{name: name, status: "pass"}
	}
	if mode == "accept" {
		return result{name: name, status: "fail", reason: firstErrorLine(errOut.String())}
	}
	// Missed rejection: report rustc's error codes for the test.
	return result{name: name, status: "fail", reason: "rustc: " + strings.TrimSpace(string(codes))}
}

// testName is the corpus name of a test file: its base name, or for a
// directory test (NAME.rs/main.rs) or cargo project (NAME/Cargo.toml) the
// directory's.
func testName(file string) string {
	if b := filepath.Base(file); b == "main.rs" || b == "Cargo.toml" {
		return filepath.Base(filepath.Dir(file))
	}
	return filepath.Base(file)
}

// edition returns the `--edition N` flag a test's header asks for, if any.
func edition(file string) []string {
	if src, err := os.ReadFile(file); err == nil {
		if ed, ok := syntax.HeaderEdition(string(src)); ok {
			return []string{"--edition", strconv.Itoa(int(ed))}
		}
	}
	return nil
}

// check runs one program and compares it with rustc's recorded behaviour.
// With tmp set it builds a native binary there first and runs that. A cargo
// project (NAME/Cargo.toml, recorded as NAME/expected.stdout from
// `cargo run --release`) is always built natively, in release mode.
func check(bin, file string, timeout time.Duration, tmp string, buildTimeout time.Duration) result {
	name := testName(file)
	base := strings.TrimSuffix(file, ".rs")
	buildArgs := func(exe string) []string {
		return append(append(append([]string{"build"}, edition(file)...), "-o", exe), file)
	}
	switch filepath.Base(file) {
	case "main.rs":
		base = strings.TrimSuffix(filepath.Dir(file), ".rs") // NAME.rs/main.rs records NAME.stdout
	case "Cargo.toml":
		base = filepath.Join(filepath.Dir(file), "expected")
		buildArgs = func(exe string) []string {
			return []string{"cargo", "build", "--release", "--manifest-path", file, "-o", exe}
		}
		if tmp == "" {
			return result{name: name, status: "fail", reason: "cargo projects need -native"}
		}
	}
	want, err := os.ReadFile(base + ".stdout")
	if err != nil {
		return result{name: name, status: "fail", reason: "no recorded output"}
	}
	wantCode := 0
	if b, err := os.ReadFile(base + ".exit"); err == nil {
		wantCode, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	argv := append(append([]string{bin, "run"}, edition(file)...), file)
	if tmp != "" {
		exe := filepath.Join(tmp, strings.ReplaceAll(strings.TrimPrefix(base, "/"), "/", "_"))
		bctx, bcancel := context.WithTimeout(context.Background(), buildTimeout)
		defer bcancel()
		b := exec.CommandContext(bctx, bin, buildArgs(exe)...)
		b.Dir = filepath.Dir(file)
		var berr bytes.Buffer
		b.Stderr = &berr
		if err := runGroup(b); err != nil {
			if bctx.Err() == context.DeadlineExceeded {
				return result{name: name, status: "timeout", reason: "build timeout"}
			}
			return result{name: name, status: "fail", reason: "build: " + buildErrorLine(berr.String())}
		}
		defer os.Remove(exe)
		argv = []string{exe}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = filepath.Dir(file)
	if b, err := os.ReadFile(base + ".stdin"); err == nil {
		cmd.Stdin = bytes.NewReader(b)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	runErr := runGroup(cmd)
	if ctx.Err() == context.DeadlineExceeded {
		return result{name: name, status: "timeout", reason: "timeout"}
	}
	code := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			return result{name: name, status: "fail", reason: runErr.Error()}
		}
	}
	if code == wantCode && bytes.Equal(out.Bytes(), want) {
		return result{name: name, status: "pass"}
	}
	reason := firstErrorLine(errOut.String())
	if reason == "" {
		switch {
		case code != wantCode:
			reason = fmt.Sprintf("exit %d, want %d", code, wantCode)
		default:
			reason = "stdout mismatch"
		}
	}
	return result{name: name, status: "fail", reason: reason}
}

// buildErrorLine is firstErrorLine for `gorust build` output, where a C
// compiler diagnostic is reported by its "error:" line (path and line dropped)
// rather than the "In function" header before it.
func buildErrorLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if i := strings.Index(line, ": error: "); i >= 0 && strings.Contains(line[:i], ".c:") {
			return "cc: " + strings.TrimSpace(line[i+2:])
		}
	}
	return firstErrorLine(s)
}

// firstErrorLine extracts a normalized failure reason from stderr.
func firstErrorLine(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if j := strings.Index(line, " (at "); j >= 0 {
			line = line[:j]
		}
		if strings.HasPrefix(line, "thread '") && i+1 < len(lines) {
			line = "panic: " + strings.TrimSpace(lines[i+1])
		} else if strings.HasPrefix(line, "panic:") || strings.HasPrefix(line, "goroutine ") {
			line = "go " + line
		}
		if len(line) > 140 {
			line = line[:140]
		}
		return line
	}
	return ""
}
