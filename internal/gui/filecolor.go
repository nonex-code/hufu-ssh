package gui

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// File kinds, as a file manager colors them: what it is comes before what it
// is called. The colors come from the app theme (fileColor), so they stay
// legible in every theme and follow it rather than a fixed light/dark pair.
type fileKind int

const (
	fileNormal fileKind = iota
	fileDir
	fileLink
	fileExec
	fileArchive
	fileMedia
	fileSpecial
	fileHidden
)

var archiveExts = map[string]bool{
	".zip": true, ".tar": true, ".gz": true, ".tgz": true, ".bz2": true,
	".xz": true, ".zst": true, ".7z": true, ".rar": true, ".jar": true,
	".deb": true, ".rpm": true, ".apk": true, ".lz4": true,
}

var mediaExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".svg": true, ".ico": true, ".bmp": true, ".tiff": true,
	".mp4": true, ".mkv": true, ".webm": true, ".avi": true, ".mov": true,
	".mp3": true, ".flac": true, ".wav": true, ".ogg": true, ".m4a": true,
}

// kindOf classifies an entry from its name, mode and link flag.
func kindOf(e agent.FileEntry) fileKind {
	mode := e.Mode
	if mode == "" {
		switch {
		case e.Link:
			return fileLink
		case e.Dir:
			return fileDir
		}
		return fileNormal
	}
	switch mode[0] {
	case 'L', 'l':
		return fileLink
	case 'p', 'S', 'c', 'D', '?':
		return fileSpecial
	case 'd':
		return fileDir
	}
	if strings.Contains(mode[1:], "x") {
		return fileExec
	}
	name := strings.ToLower(e.Name)
	ext := filepath.Ext(name)
	if archiveExts[ext] {
		return fileArchive
	}
	if mediaExts[ext] {
		return fileMedia
	}
	if strings.HasPrefix(name, ".") {
		return fileHidden
	}
	return fileNormal
}

// fileColor is the name's color in the file pane: every color is taken from or
// mixed out of the app theme, so the six themes keep their own look (树影's
// greens, 灯火's lamp light) instead of the fixed GitHub hexes that only knew
// light from dark. The reading stays the one a file manager uses: folders wear
// the accent, executables the theme's success color, archives its warning,
// special files its danger; links and media files take a mix of the accent
// with the success / danger side so each kind has its own color; hidden names
// stay muted and ordinary files keep the text color.
func fileColor(e agent.FileEntry, t *ui.Theme) ui.Color {
	switch kindOf(e) {
	case fileDir:
		return t.Accent
	case fileLink:
		return t.Accent.Mix(t.Success, 0.5)
	case fileExec:
		return t.Success
	case fileArchive:
		return t.Warning
	case fileMedia:
		return t.Accent.Mix(t.Danger, 0.5)
	case fileSpecial:
		return t.Danger
	case fileHidden:
		return t.TextMuted
	}
	return t.Text
}

// modeColor colors the symbolic permissions: executable bits in green,
// anything that lets others write or setuid/setgid in the warning color.
func modeColor(e agent.FileEntry, t *ui.Theme) ui.Color {
	mode := e.Mode
	if len(mode) < 10 {
		return t.TextMuted
	}
	perm := mode[1:]
	if strings.ContainsAny(perm, "sS") || perm[7] == 'w' || mode[0] == 'd' && perm[7] == 'w' {
		return t.Warning
	}
	if mode[0] != 'd' && strings.Contains(perm, "x") {
		return fileColor(e, t)
	}
	return t.TextMuted
}

// modeText is the permissions without the type character, which the mark and
// the kind already show.
func modeText(e agent.FileEntry) string {
	if len(e.Mode) >= 10 {
		return e.Mode[1:]
	}
	return e.Mode
}
