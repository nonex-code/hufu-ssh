package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// releasePlatform is one entry in the release matrix. Every platform gets an
// archive named hufu-ssh-<version>-<goos>-<goarch>; the terminal library is
// available for all of them in mygo's manifest.
type releasePlatform struct {
	GOOS   string
	GOARCH string
	Runner string
}

// releasePlatforms is the single source of truth for F7.1.1: both the local
// `make dist` target and the GitHub release matrix build amd64 and arm64.
var releasePlatforms = []releasePlatform{
	{"linux", "amd64", "ubuntu-latest"},
	{"linux", "arm64", "ubuntu-latest"},
	{"darwin", "amd64", "macos-15-intel"},
	{"darwin", "arm64", "macos-15"},
	{"windows", "amd64", "windows-latest"},
	{"windows", "arm64", "windows-latest"},
}

// cmdPlatforms prints the matrix for Make. The default is the space-separated
// goos/goarch form `for p in ...` consumes.
func cmdPlatforms(args []string) {
	fs := flag.NewFlagSet("platforms", flag.ExitOnError)
	format := fs.String("format", "make", "make or lines")
	if err := fs.Parse(args); err != nil {
		fatal(err)
	}
	switch *format {
	case "make":
		parts := make([]string, 0, len(releasePlatforms))
		for _, p := range releasePlatforms {
			parts = append(parts, p.GOOS+"/"+p.GOARCH)
		}
		fmt.Println(strings.Join(parts, " "))
	case "lines":
		for _, p := range releasePlatforms {
			fmt.Printf("%s/%s %s\n", p.GOOS, p.GOARCH, p.Runner)
		}
	default:
		fmt.Fprintf(os.Stderr, "buildtool: unknown platform format %q\n", *format)
		os.Exit(2)
	}
}
