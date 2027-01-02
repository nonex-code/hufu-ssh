package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// sumsFile is the checksum manifest the release publishes next to the
// archives, and the one this tool writes.
const sumsFile = "SHA256SUMS.txt"

// archivePrefix is the binary name every release archive carries, split so this
// file reads the same as package.go without repeating the literal.
const archivePrefix = "hufu-" + "ssh-"

// cmdVerify checks that a release directory holds exactly the archives the
// release matrix promises for one version, and that SHA256SUMS.txt covers each
// of them with the hash the file actually has.
//
// The publish job runs it before anything is uploaded. The matrix has lost a
// platform before (v0.3.1 shipped four archives while the workflow declared
// six), and the checksums step alone cannot notice: it hashes whatever it
// finds and fails only when the directory is empty.
func cmdVerify(args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	dir := fs.String("dir", "build", "directory holding the release archives")
	version := fs.String("version", "", "release version, without a leading v")
	if err := fs.Parse(args); err != nil {
		fatal(err)
	}
	if *version == "" {
		fatal(fmt.Errorf("verify needs -version"))
	}
	if err := verifyRelease(*dir, *version); err != nil {
		fatal(err)
	}
	fmt.Printf("verify: %s holds all %d archives and %s covers them\n",
		*dir, len(expectedArchives(*version)), sumsFile)
}

// archiveName is the release asset name for one platform: the same shape
// package.go writes, so the two cannot drift.
func archiveName(ver, goos, goarch string) string {
	name := archivePrefix + ver + "-" + goos + "-" + goarch
	if goos == "windows" {
		return name + ".zip"
	}
	return name + ".tar.gz"
}

// expectedArchives is the archive name of every platform in releasePlatforms,
// sorted, so the comparison is about the set and not about listing order.
func expectedArchives(version string) []string {
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	names := make([]string, 0, len(releasePlatforms))
	for _, p := range releasePlatforms {
		names = append(names, archiveName(ver, p.GOOS, p.GOARCH))
	}
	sort.Strings(names)
	return names
}

// verifyRelease names every problem it finds instead of stopping at the first
// one: a release that fails should say what is missing in one look.
func verifyRelease(dir, version string) error {
	want := expectedArchives(version)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read %s: %w", dir, err)
	}
	allowed := map[string]bool{sumsFile: true}
	for _, w := range want {
		allowed[w] = true
	}
	present := map[string]bool{}
	var extra []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		present[e.Name()] = true
		if !allowed[e.Name()] {
			extra = append(extra, e.Name())
		}
	}

	var problems []string
	var missing []string
	for _, w := range want {
		if !present[w] {
			missing = append(missing, w)
		}
	}
	if len(missing) > 0 {
		problems = append(problems, fmt.Sprintf("missing %d of %d archives: %s",
			len(missing), len(want), strings.Join(missing, ", ")))
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		problems = append(problems, fmt.Sprintf("%d unexpected file(s): %s",
			len(extra), strings.Join(extra, ", ")))
	}
	if !present[sumsFile] {
		problems = append(problems, sumsFile+" is missing")
	} else {
		sums, err := readSums(filepath.Join(dir, sumsFile))
		if err != nil {
			problems = append(problems, err.Error())
		} else {
			for _, w := range want {
				if !present[w] {
					continue
				}
				line, ok := sums[w]
				if !ok {
					problems = append(problems, sumsFile+" has no line for "+w)
					continue
				}
				got, err := fileSHA256(filepath.Join(dir, w))
				if err != nil {
					problems = append(problems, err.Error())
					continue
				}
				if !strings.EqualFold(line, got) {
					problems = append(problems, fmt.Sprintf("%s: %s says %s, the file hashes to %s", w, sumsFile, line, got))
				}
			}
			for name := range sums {
				if name == sumsFile {
					continue
				}
				if !allowed[name] {
					problems = append(problems, sumsFile+" names a file that is not part of this release: "+name)
				}
			}
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("release %s in %s is not complete:\n  - %s",
			strings.TrimPrefix(strings.TrimSpace(version), "v"), dir, strings.Join(problems, "\n  - "))
	}
	return nil
}

// readSums reads "sha256  name" lines into a map. A malformed line is an
// error: a checksum manifest nobody can parse must never pass a gate.
func readSums(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("%s line %d: want a sha256 and a name, got %q", sumsFile, n, line)
		}
		out[fields[1]] = fields[0]
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
