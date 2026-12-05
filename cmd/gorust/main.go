// Command gorust runs Rust programs.
package main

import (
	"fmt"
	"os"
	"runtime/pprof"

	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gorust run <file.rs> [args...]\n       gorust parse <file.rs>")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 3 {
		usage()
	}
	file := os.Args[2]
	src, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	switch os.Args[1] {
	case "parse":
		if _, err := syntax.ParseFile(file, string(src)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "run":
		if path := os.Getenv("GORUST_CPUPROFILE"); path != "" {
			f, err := os.Create(path)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			pprof.StartCPUProfile(f)
			code := interp.Run(file, string(src), os.Args[3:], os.Stdin, os.Stdout, os.Stderr)
			pprof.StopCPUProfile()
			f.Close()
			os.Exit(code)
		}
		os.Exit(interp.Run(file, string(src), os.Args[3:], os.Stdin, os.Stdout, os.Stderr))
	default:
		usage()
	}
}
