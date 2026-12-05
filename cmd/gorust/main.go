// Command gorust runs Rust programs.
package main

import (
	"fmt"
	"os"
	"runtime/pprof"
	"strconv"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gorust run [--edition 2015|2018|2021|2024] <file.rs> [args...]\n       gorust check [--edition ...] <file.rs>   # compile errors only, no run\n       gorust parse [--edition ...] <file.rs>")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 3 {
		usage()
	}
	cmd, rest := os.Args[1], os.Args[2:]
	ed := syntax.Edition2021
	if rest[0] == "--edition" {
		if len(rest) < 3 {
			usage()
		}
		n, err := strconv.Atoi(rest[1])
		if err != nil || (n != 2015 && n != 2018 && n != 2021 && n != 2024) {
			usage()
		}
		ed, rest = syntax.Edition(n), rest[2:]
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
		os.Exit(interp.Check(file, string(src), ed, os.Stderr))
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
