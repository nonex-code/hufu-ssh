package container

import (
	"fmt"
	"regexp"
	"strings"
)

// The 镜像 tab's command builders: pull, search, load, build, the two prunes
// and the per image verbs push / save / tag / rmi. Everything here is pure —
// no IO, no daemon — so a headless test can pin every command word. The values
// are validated first and quoted with Quote afterwards: validation refuses what
// is not an image reference, a path or a search term, and Quote keeps what
// passes from ending its own quoting, so no user input reaches the remote shell
// as anything but one word.

// Limits of the values these commands accept.
const (
	imageRefMaxLen    = 255
	imagePathMaxLen   = 4096
	imageSearchMaxLen = 128
)

// imageRefRe is the shape of an image reference or tag: a repository with an
// optional registry host, port, path, tag or digest. A leading '-' is refused
// (it would parse as a flag) and so is every shell metacharacter.
var imageRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+-]*$`)

// imageSearchRe is a search term: a name, optionally with a namespace. Like
// imageRefRe it refuses a leading '-' so a term can never become a flag.
var imageSearchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]*$`)

// ValidateImageRef checks an image reference before a command uses it. The same
// rules cover a tag a build or a `tag` writes: docker reads both the same way.
func ValidateImageRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("container: an image reference is required")
	}
	if len(ref) > imageRefMaxLen {
		return fmt.Errorf("container: refusing a %d character image reference", len(ref))
	}
	if strings.ContainsAny(ref, "\x00\r\n") {
		return fmt.Errorf("container: an image reference must be one value (no newline or NUL)")
	}
	if !imageRefRe.MatchString(ref) {
		return fmt.Errorf("container: refusing image reference %q: letters, digits, '_', '.', ':', '@', '/' and '-' only, and it cannot start with '-'", ref)
	}
	return nil
}

// ValidateImagePath checks a path on the host (a tar to load, a file to save
// into, a build context). Unlike a reference or a search term it gets no
// character whitelist: a real path holds spaces, apostrophes and even ';', and
// refusing those would refuse real files. What makes it one word is Quote —
// which escapes every single quote — so the check here is only that it is one
// value, is not absurdly long, and cannot start with '-' (how a path would turn
// into a flag). ValidateComposeDir follows the same rule.
func ValidateImagePath(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("container: a file path on the host is required")
	}
	if len(path) > imagePathMaxLen {
		return fmt.Errorf("container: refusing a %d character path", len(path))
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return fmt.Errorf("container: a path must be one value (no newline or NUL)")
	}
	if strings.HasPrefix(path, "-") {
		return fmt.Errorf("container: refusing path %q: a path cannot start with '-'", path)
	}
	return nil
}

// ValidateImageSearchTerm checks the term a search sends to the registry.
func ValidateImageSearchTerm(term string) error {
	term = strings.TrimSpace(term)
	if term == "" {
		return fmt.Errorf("container: a search term is required")
	}
	if len(term) > imageSearchMaxLen {
		return fmt.Errorf("container: refusing a %d character search term", len(term))
	}
	if !imageSearchRe.MatchString(term) {
		return fmt.Errorf("container: refusing search term %q: letters, digits, '_', '.', ':', '@', '/' and '-' only, and it cannot start with '-'", term)
	}
	return nil
}

// PullImageCommand builds `pull <ref>`. It is also the 更新 of one image: an
// update in docker and podman is a pull of the same reference.
func PullImageCommand(b Backend, ref string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageRef(ref); err != nil {
		return "", err
	}
	return exe + " pull " + Quote(strings.TrimSpace(ref)), nil
}

// The --format templates of a search. The two runtimes name the star and the
// official columns differently — docker has .StarCount/.IsOfficial, podman has
// .Stars/.Official — so each backend gets its own line. Tabs separate the
// columns the way the list templates of container.go do, and ParseImageSearch
// reads them back from the end of the line, so a description that happens to
// carry a tab still cannot move the star and official columns.
const (
	imageSearchFormatDocker = `{{.Name}}\t{{.Description}}\t{{.StarCount}}\t{{.IsOfficial}}`
	imageSearchFormatPodman = `{{.Name}}\t{{.Description}}\t{{.Stars}}\t{{.Official}}`
)

// SearchImageCommand builds `search <term>` with the tab separated format. It
// is a read: it changes nothing on the host and needs no approval.
func SearchImageCommand(b Backend, term string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageSearchTerm(term); err != nil {
		return "", err
	}
	format := imageSearchFormatDocker
	if b == BackendPodman {
		format = imageSearchFormatPodman
	}
	return exe + " search --format " + Quote(format) + " " + Quote(strings.TrimSpace(term)), nil
}

// ImageSearchResult is one row of a search: the name the registry offers, what
// the registry says about it, its star count and whether it is the official
// image of that name.
type ImageSearchResult struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Stars       string `json:"stars"`
	Official    bool   `json:"official"`
}

// ParseImageSearch reads the tab separated search output. Rows are read from
// the end of the line (official, then stars) and the description is everything
// between the name and those two, so a tab inside a description keeps its
// column. A line with fewer than four columns — a banner, a warning, the
// "NAME DESCRIPTION STARS OFFICIAL" header of an older runtime that ignored
// --format — is skipped instead of shown as a result.
func ParseImageSearch(out string) []ImageSearchResult {
	var rows []ImageSearchResult
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 4 {
			continue
		}
		name := strings.TrimSpace(f[0])
		if name == "" || strings.EqualFold(name, "NAME") {
			continue
		}
		rows = append(rows, ImageSearchResult{
			Name:        name,
			Description: strings.TrimSpace(strings.Join(f[1:len(f)-2], " ")),
			Stars:       strings.TrimSpace(f[len(f)-2]),
			Official:    strings.EqualFold(strings.TrimSpace(f[len(f)-1]), "true"),
		})
	}
	return rows
}

// LoadImageCommand builds `load -i <hostPath>`: import a tar that is already on
// the host. A tar on the local machine is uploaded first and then loaded with
// this same command.
func LoadImageCommand(b Backend, hostPath string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImagePath(hostPath); err != nil {
		return "", err
	}
	return exe + " load -i " + Quote(strings.TrimSpace(hostPath)), nil
}

// BuildImageCommand builds `build -t <tag> [-f <dockerfile>] <context>` from a
// directory that is on the host. The context is required: a build without one
// would read the daemon's own working directory, which is not what the form
// asks for.
func BuildImageCommand(b Backend, tag, dockerfile, contextDir string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageRef(tag); err != nil {
		return "", err
	}
	if err := ValidateImagePath(contextDir); err != nil {
		return "", err
	}
	cmd := exe + " build -t " + Quote(strings.TrimSpace(tag))
	if strings.TrimSpace(dockerfile) != "" {
		if err := ValidateImagePath(dockerfile); err != nil {
			return "", err
		}
		cmd += " -f " + Quote(strings.TrimSpace(dockerfile))
	}
	return cmd + " " + Quote(strings.TrimSpace(contextDir)), nil
}

// BuilderPruneCommand builds `builder prune -f`. The -f is not optional: the
// runtime asks "Are you sure?" on stdin without it, and an OpExec has no stdin,
// so the command would hang until the byte cap or the timeout instead of
// answering. The confirmation strip shows the -f, so nothing is hidden.
func BuilderPruneCommand(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " builder prune -f", nil
}

// ImagePruneCommand builds `image prune -f [-a]`: unused images, and with -a
// every image no container references. Not to be confused with
// BuilderPruneCommand, which drops the build cache instead.
func ImagePruneCommand(b Backend, all bool) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	cmd := exe + " image prune -f"
	if all {
		cmd += " -a"
	}
	return cmd, nil
}

// PushImageCommand builds `push <ref>`.
func PushImageCommand(b Backend, ref string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageRef(ref); err != nil {
		return "", err
	}
	return exe + " push " + Quote(strings.TrimSpace(ref)), nil
}

// SaveImageCommand builds `save -o <hostPath> <ref>`: the export stays on the
// host, at the path the confirmation strip shows.
func SaveImageCommand(b Backend, ref, hostPath string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageRef(ref); err != nil {
		return "", err
	}
	if err := ValidateImagePath(hostPath); err != nil {
		return "", err
	}
	return exe + " save -o " + Quote(strings.TrimSpace(hostPath)) + " " + Quote(strings.TrimSpace(ref)), nil
}

// TagImageCommand builds `tag <src> <dst>`.
func TagImageCommand(b Backend, src, dst string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageRef(src); err != nil {
		return "", err
	}
	if err := ValidateImageRef(dst); err != nil {
		return "", err
	}
	if strings.TrimSpace(src) == strings.TrimSpace(dst) {
		return "", fmt.Errorf("container: the new tag must differ from the image reference")
	}
	return exe + " tag " + Quote(strings.TrimSpace(src)) + " " + Quote(strings.TrimSpace(dst)), nil
}

// RemoveImageCommand builds `rmi [-f] <ref>`. force is a real -f (unlike the
// container rm, which deliberately has none): removing an image a container
// still references fails without it, and the confirmation strip spells the -f
// out before anything runs.
func RemoveImageCommand(b Backend, ref string, force bool) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	if err := ValidateImageRef(ref); err != nil {
		return "", err
	}
	cmd := exe + " rmi "
	if force {
		cmd += "-f "
	}
	return cmd + Quote(strings.TrimSpace(ref)), nil
}
