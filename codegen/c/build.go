package cgen

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/mir"
	"github.com/TechDufus/go-rust/syntax"
)

// BuildOptions configures `gorust build`.
type BuildOptions struct {
	Edition    syntax.Edition
	Cfg        []string
	Externs    []interp.ExternCrateSpec
	ProcMacros []interp.ProcMacroSpec
	Optimize   bool     // -O / --release (-O3)
	Output     string   // -o <path>
	Emit       string   // "bin" (default), "mir", "c"
	CC         string   // C compiler override (default: $CC or "cc")
	LinkFlags  []string // extra linker flags, e.g. -lfoo, -Ldir
	CrateName  string   // root crate name (cargo target); empty: file stem
}

// Build loads, statically checks, lowers to MIR, emits C11, and compiles to a
// native binary (or emits MIR/C when opts.Emit is "mir" or "c").
func Build(file, src string, opts BuildOptions, stdout, stderr io.Writer) int {
	if opts.Edition == 0 {
		opts.Edition = syntax.Edition2021
	}
	if opts.Emit == "" {
		opts.Emit = "bin"
	}
	cfg := opts.Cfg
	if opts.Optimize {
		// rustc turns debug_assertions / overflow_checks off when optimizing.
		cfg = append(append([]string{}, cfg...), syntax.ReleaseCfgSpec)
	}

	cp, code := interp.LoadAndCheck(file, src, opts.Edition, interp.CheckOptions{
		CrateType:  "bin",
		Cfg:        cfg,
		Externs:    opts.Externs,
		ProcMacros: opts.ProcMacros,
		CrateName:  opts.CrateName,
	}, stderr)
	if code != 0 || cp == nil {
		return code
	}

	prog, err := mir.Lower(cp)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if opts.Emit == "mir" {
		mirText := prog.Format()
		if opts.Output != "" {
			if err := os.WriteFile(opts.Output, []byte(mirText), 0o644); err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return 1
			}
		} else {
			io.WriteString(stdout, mirText)
		}
		return 0
	}

	cSrc, err := EmitWithOptions(prog, EmitOptions{DebugOverflow: !opts.Optimize})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if opts.Emit == "c" {
		if opts.Output != "" {
			if err := os.WriteFile(opts.Output, []byte(cSrc), 0o644); err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return 1
			}
		} else {
			io.WriteString(stdout, cSrc)
		}
		return 0
	}

	outBin := opts.Output
	if outBin == "" {
		base := filepath.Base(file)
		outBin = strings.TrimSuffix(base, filepath.Ext(base))
		if outBin == "" || outBin == file {
			outBin = "a.out"
		}
	}

	tmpDir, err := os.MkdirTemp("", "gorust-build-*")
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	cPath := filepath.Join(tmpDir, "out.c")
	if err := os.WriteFile(cPath, []byte(cSrc), 0o600); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	cc := opts.CC
	if cc == "" {
		cc = os.Getenv("CC")
	}
	if cc == "" {
		cc = "cc"
	}

	args := []string{"-std=c11", "-fno-strict-aliasing", "-ffp-contract=off", "-Wno-unused-label", "-Wno-unused-variable", "-Wno-unused-function"}
	if opts.Optimize {
		args = append(args, "-O3", "-DNDEBUG")
	} else {
		args = append(args, "-O0")
	}
	args = append(args, cPath, "-o", outBin, "-lm")
	if runtime.GOOS != "windows" {
		args = append(args, "-lpthread")
	}
	args = append(args, opts.LinkFlags...)

	cmd := exec.Command(cc, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "error: C compilation failed (%s): %v\n", cc, err)
		return 1
	}
	return 0
}
