package ai

import (
	"bufio"
	"os"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

const (
	// MemoryMaxBytes is the largest memory file the engine loads. A larger
	// file is cut and the model is told why.
	MemoryMaxBytes = 64 << 10
	// MemoryMaxLines is the default prefix injected into the prompt.
	MemoryMaxLines = 200
)

// LoadMemory reads the long-term memory file. A missing file is not an error:
// memory is optional and the user may never have created one.
func LoadMemory(cfg config.AIConfig) (string, error) {
	if !cfg.Memory.Enabled || strings.TrimSpace(cfg.Memory.Path) == "" {
		return "", nil
	}
	f, err := os.Open(cfg.Memory.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()

	var b strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	lines := 0
	truncated := false
	for sc.Scan() {
		if lines >= MemoryMaxLines || b.Len() >= MemoryMaxBytes {
			truncated = true
			break
		}
		line := sc.Text()
		if b.Len()+len(line)+1 > MemoryMaxBytes {
			truncated = true
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		lines++
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	text := b.String()
	if truncated {
		text += "\n…（记忆已截断，只注入前 200 行 / 64 KB）"
	}
	return text, nil
}

// MemoryPrompt wraps loaded memory in a stable heading. Keeping the heading in
// one place makes the tests and the settings preview agree.
func MemoryPrompt(memory string) string {
	memory = strings.TrimSpace(memory)
	if memory == "" {
		return ""
	}
	return "## 长期记忆\n" + memory
}
