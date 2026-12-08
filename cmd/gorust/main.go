// Command gorust runs Rust programs.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"

	"github.com/TechDufus/go-rust/codegen/c"
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// version is set at release build time (-ldflags "-X main.version=v1.2.3").
var version = "dev"

// buildVersion reports the release version, else the module version of a
// `go install ...@version` build.
func buildVersion() string {
	if version == "dev" {
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			return bi.Main.Version
		}
	}
	return version
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gorust run [--edition 2015|2018|2021|2024] [--cfg <spec>]... <file.rs> [args...]\n       gorust build [-O|--release] [-o <out>] [--emit=bin|c|mir] [-l <lib>]... [--edition ...] [--cfg <spec>]... <file.rs>\n       gorust check [--edition ...] [--crate-type bin|lib] [--cfg <spec>]... <file.rs>   # compile errors only, no run\n       gorust parse [--edition ...] [--cfg <spec>]... <file.rs>\n       gorust version")
	os.Exit(2)
}

func validCrateType(s string) bool {
	switch s {
	case "bin", "lib", "rlib", "dylib", "cdylib", "staticlib", "proc-macro":
		return true
	}
	return false
}

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println("gorust", buildVersion())
		return
	}
	if len(os.Args) < 3 {
		usage()
	}
	cmd, rest := os.Args[1], os.Args[2:]
	ed := syntax.Edition2021
	crateType := ""
	var cfgs []string
	var optimize bool
	var outPath string
	var emitKind string
	var linkFlags []string
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		arg := rest[0]
		switch {
		case arg == "-O" || arg == "--release":
			optimize = true
			rest = rest[1:]
		case arg == "-o" || strings.HasPrefix(arg, "-o="):
			if strings.HasPrefix(arg, "-o=") {
				outPath, rest = strings.TrimPrefix(arg, "-o="), rest[1:]
			} else {
				if len(rest) < 3 {
					usage()
				}
				outPath, rest = rest[1], rest[2:]
			}
		case arg == "--emit" || strings.HasPrefix(arg, "--emit="):
			if strings.HasPrefix(arg, "--emit=") {
				emitKind, rest = strings.TrimPrefix(arg, "--emit="), rest[1:]
			} else {
				if len(rest) < 3 {
					usage()
				}
				emitKind, rest = rest[1], rest[2:]
			}
			if emitKind != "bin" && emitKind != "c" && emitKind != "mir" {
				usage()
			}
		case arg == "-l" || strings.HasPrefix(arg, "-l"):
			if arg == "-l" {
				if len(rest) < 3 {
					usage()
				}
				linkFlags = append(linkFlags, "-l"+rest[1])
				rest = rest[2:]
			} else {
				linkFlags = append(linkFlags, arg)
				rest = rest[1:]
			}
		case arg == "--edition" || strings.HasPrefix(arg, "--edition="):
			var val string
			if strings.HasPrefix(arg, "--edition=") {
				val, rest = strings.TrimPrefix(arg, "--edition="), rest[1:]
			} else {
				if len(rest) < 3 {
					usage()
				}
				val, rest = rest[1], rest[2:]
			}
			n, err := strconv.Atoi(val)
			if err != nil || (n != 2015 && n != 2018 && n != 2021 && n != 2024) {
				usage()
			}
			ed = syntax.Edition(n)
		case arg == "--crate-type" || strings.HasPrefix(arg, "--crate-type="):
			var val string
			if strings.HasPrefix(arg, "--crate-type=") {
				val, rest = strings.TrimPrefix(arg, "--crate-type="), rest[1:]
			} else {
				if len(rest) < 3 {
					usage()
				}
				val, rest = rest[1], rest[2:]
			}
			if !validCrateType(val) {
				usage()
			}
			crateType = val
		case arg == "--cfg" || strings.HasPrefix(arg, "--cfg="):
			var val string
			if strings.HasPrefix(arg, "--cfg=") {
				val, rest = strings.TrimPrefix(arg, "--cfg="), rest[1:]
			} else {
				if len(rest) < 3 {
					usage()
				}
				val, rest = rest[1], rest[2:]
			}
			if _, err := syntax.ParseCfgSpecs([]string{val}); err != nil {
				fmt.Fprintf(os.Stderr, "error: invalid --cfg %q: %v\n", val, err)
				os.Exit(2)
			}
			cfgs = append(cfgs, val)
		default:
			usage()
		}
	}
	if len(rest) == 0 {
		usage()
	}
	file := rest[0]
	src, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	switch cmd {
	case "parse":
		if len(cfgs) > 0 {
			if cfgFlags, err := syntax.ParseCfgSpecs(cfgs); err == nil {
				defer syntax.SetCfgFlags(cfgFlags)()
			}
		}
		if _, err := syntax.ParseFile(file, string(src), ed); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "build":
		os.Exit(cgen.Build(file, string(src), cgen.BuildOptions{
			Edition:   ed,
			Cfg:       cfgs,
			Optimize:  optimize,
			Output:    outPath,
			Emit:      emitKind,
			LinkFlags: linkFlags,
		}, os.Stdout, os.Stderr))
	case "check":
		os.Exit(interp.CheckWithOptions(file, string(src), ed, interp.CheckOptions{
			CrateType: crateType,
			Cfg:       cfgs,
		}, os.Stderr))
	case "run":
		if path := os.Getenv("GORUST_CPUPROFILE"); path != "" {
			f, err := os.Create(path)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			pprof.StartCPUProfile(f)
			code := interp.RunWithCfg(file, string(src), ed, cfgs, rest[1:], os.Stdin, os.Stdout, os.Stderr)
			pprof.StopCPUProfile()
			f.Close()
			os.Exit(code)
		}
		os.Exit(interp.RunWithCfg(file, string(src), ed, cfgs, rest[1:], os.Stdin, os.Stdout, os.Stderr))
	default:
		usage()
	}
}
