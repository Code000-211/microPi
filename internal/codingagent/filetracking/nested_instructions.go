package filetracking

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/internal/text"
)

// MaxNestedInstructionBytes caps each lazily discovered nested AGENTS.md/CLAUDE.md file at 32 KiB.
//
// µPi: prevents oversized subdirectory instruction files from blowing context budgets.
const MaxNestedInstructionBytes = 32 * 1024

const nestedInstructionTruncatedNotice = "\n[... truncated at 32 KiB ...]"

var nestedInstructionCandidates = []string{
	"AGENTS.override.md",
	"AGENTS.md",
	"AGENTS.MD",
	"CLAUDE.md",
	"CLAUDE.MD",
}

// InstructionFile represents a discovered nested instruction file and its BOM-stripped content.
type InstructionFile struct {
	Path    string
	Content string
}

type cachedInstruction struct {
	file *InstructionFile
}

func nestedInstructionsDisabledByEnv() bool {
	return strings.TrimSpace(os.Getenv("MICROPI_NESTED_INSTRUCTIONS")) == "0" ||
		strings.TrimSpace(os.Getenv("PI_NESTED_INSTRUCTIONS")) == "0"
}

func truncateUTF8Bytes(b []byte, maxBytes int) []byte {
	if len(b) <= maxBytes {
		return b
	}
	cut := maxBytes
	for cut > 0 && cut > maxBytes-4 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return b[:cut]
}

func isWithinRealRoot(realRoot, targetPath string) bool {
	if realRoot == "" {
		return false
	}
	realTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func loadInstructionFileFromDir(dir, realRoot string) *InstructionFile {
	if !isWithinRealRoot(realRoot, dir) {
		return nil
	}
	for _, filename := range nestedInstructionCandidates {
		filePath := filepath.Join(dir, filename)
		if !isWithinRealRoot(realRoot, filePath) {
			continue
		}
		info, err := os.Stat(filePath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		f, err := os.Open(filePath)
		if err != nil {
			continue
		}
		// µPi: cap read at 32 KiB + 1 byte (plus 3-byte BOM headroom) so huge files are never read unbounded into memory.
		const readLimit = MaxNestedInstructionBytes + 4
		data, err := io.ReadAll(io.LimitReader(f, readLimit))
		_ = f.Close()
		if err != nil {
			continue
		}
		// Strip UTF-8 BOM before applying the 32 KiB cap.
		if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
			data = data[3:]
		}
		truncated := len(data) > MaxNestedInstructionBytes
		if truncated {
			data = truncateUTF8Bytes(data, MaxNestedInstructionBytes)
		}
		_, content := text.SplitBom(string(data))
		if truncated {
			content += nestedInstructionTruncatedNotice
		}
		return &InstructionFile{
			Path:    filePath,
			Content: content,
		}
	}
	return nil
}

// FormatNestedInstructionsReminder formats nested AGENTS.md / CLAUDE.md files discovered on read
// into a <system-reminder> block.
func FormatNestedInstructionsReminder(files []InstructionFile) string {
	if len(files) == 0 {
		return ""
	}
	frames := make([]string, len(files))
	for i, f := range files {
		trimmed := strings.TrimRightFunc(f.Content, unicode.IsSpace)
		frames[i] = fmt.Sprintf("Contents of %s:\n\n%s", f.Path, trimmed)
	}
	return fmt.Sprintf("\n\n<system-reminder>\n%s\n</system-reminder>", strings.Join(frames, "\n\n"))
}

// NestedInstructions discovers CLAUDE.md / AGENTS.md files in folders strictly below workspaceCwd,
// returning each at most once per session.
type NestedInstructions struct {
	mu                     sync.Mutex
	disabled               bool
	dirInstructionCache    map[string]cachedInstruction
	sentNestedInstructions map[string]struct{}
}

// NewNestedInstructions creates a ready-to-use NestedInstructions tracker.
func NewNestedInstructions() *NestedInstructions {
	return &NestedInstructions{
		dirInstructionCache:    make(map[string]cachedInstruction),
		sentNestedInstructions: make(map[string]struct{}),
	}
}

// SetDisabled enables or disables nested instruction discovery (e.g. for --no-context-files).
//
// µPi: M3 ↔ M4 contract for respecting NoContextFiles.
func (n *NestedInstructions) SetDisabled(disabled bool) {
	n.mu.Lock()
	n.disabled = disabled
	n.mu.Unlock()
}

// Reset clears sentNestedInstructions and the directory cache so post-compaction reads
// re-discover needed subdirectory rules fresh from disk.
//
// µPi: M3 ↔ M4 contract for post-compaction nested instruction re-discovery.
func (n *NestedInstructions) Reset() {
	n.mu.Lock()
	clear(n.sentNestedInstructions)
	clear(n.dirInstructionCache)
	n.mu.Unlock()
}

// Discover finds any unseen nested instruction files in directories strictly below workspaceCwd
// up to filepath.Dir(readAbsolutePath), ordered root-first.
func (n *NestedInstructions) Discover(readAbsolutePath, workspaceCwd string) []InstructionFile {
	if nestedInstructionsDisabledByEnv() {
		return nil
	}
	rootNorm := normalizeAbs(workspaceCwd)
	rootKey := PathKey(rootNorm)
	readNorm := normalizeAbs(readAbsolutePath)
	readKey := PathKey(readNorm)

	sep := string(os.PathSeparator)
	rootPrefix := rootKey
	if !strings.HasSuffix(rootPrefix, sep) {
		rootPrefix += sep
	}
	if !strings.HasPrefix(readKey, rootPrefix) {
		return nil
	}
	// µPi: resolve realRoot via EvalSymlinks so symlinks inside the workspace cannot escape workspaceCwd.
	realRoot, err := filepath.EvalSymlinks(rootNorm)
	if err != nil {
		return nil
	}

	// Collect ancestor directories between rootNorm (exclusive) and dirname(readNorm) (inclusive), root-first.
	var dirs []string
	currentDir := filepath.Dir(readNorm)
	for {
		currentKey := PathKey(currentDir)
		if currentKey == rootKey || !strings.HasPrefix(currentKey, rootPrefix) {
			break
		}
		dirs = append(dirs, currentDir)
		parentDir := filepath.Dir(currentDir)
		if parentDir == currentDir {
			break
		}
		currentDir = parentDir
	}
	if len(dirs) == 0 {
		return nil
	}
	// Reverse to root-first.
	for i, j := 0, len(dirs)-1; i < j; i, j = i+1, j-1 {
		dirs[i], dirs[j] = dirs[j], dirs[i]
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	if n.disabled {
		return nil
	}

	var attached []InstructionFile
	for _, dir := range dirs {
		dirKey := PathKey(dir)
		cached, ok := n.dirInstructionCache[dirKey]
		if !ok {
			if f := loadInstructionFileFromDir(dir, realRoot); f != nil {
				cached = cachedInstruction{file: f}
				n.dirInstructionCache[dirKey] = cached
			}
		}
		if cached.file == nil {
			continue
		}
		fileKey := PathKey(cached.file.Path)
		// If the user explicitly called Read on the instruction file itself, mark it as seen without duplicating it.
		if fileKey == readKey {
			n.sentNestedInstructions[fileKey] = struct{}{}
			continue
		}
		if _, sent := n.sentNestedInstructions[fileKey]; sent {
			continue
		}
		n.sentNestedInstructions[fileKey] = struct{}{}
		attached = append(attached, *cached.file)
	}
	return attached
}
