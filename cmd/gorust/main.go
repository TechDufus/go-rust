// Command gorust runs Rust programs.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"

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
	fmt.Fprintln(os.Stderr, "usage: gorust run [--edition 2015|2018|2021|2024] <file.rs> [args...]\n       gorust check [--edition ...] [--crate-type bin|lib] <file.rs>   # compile errors only, no run\n       gorust parse [--edition ...] <file.rs>\n       gorust version")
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
	for len(rest) > 0 && strings.HasPrefix(rest[0], "--") {
		arg := rest[0]
		switch {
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
		if _, err := syntax.ParseFile(file, string(src), ed); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "check":
		os.Exit(interp.CheckCrateType(file, string(src), ed, crateType, os.Stderr))
	case "run":
		if path := os.Getenv("GORUST_CPUPROFILE"); path != "" {
			f, err := os.Create(path)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			pprof.StartCPUProfile(f)
			code := interp.Run(file, string(src), ed, rest[1:], os.Stdin, os.Stdout, os.Stderr)
			pprof.StopCPUProfile()
			f.Close()
			os.Exit(code)
		}
		os.Exit(interp.Run(file, string(src), ed, rest[1:], os.Stdin, os.Stdout, os.Stderr))
	default:
		usage()
	}
}
