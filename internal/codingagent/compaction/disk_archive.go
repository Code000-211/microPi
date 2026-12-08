// SPDX-License-Identifier: MIT

package compaction

// µPi: pre-compaction disk archive (segment_NNN.md + INDEX.md) so exact tool outputs,
// file paths, and error lines remain readable via read/grep after compaction.
// Inspired by Grok Build's xai-compaction-transcript.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

const (
	// ArchiveDirName is the subdirectory under a sessionDir holding per-session archives.
	ArchiveDirName = "compaction"
	// ArchiveIndexFile is the Markdown table of contents updated on each archived segment.
	ArchiveIndexFile = "INDEX.md"
	// SegmentMaxBytes is the hard byte ceiling for a single rendered segment file (5 MiB).
	SegmentMaxBytes = 5 * 1024 * 1024
)

// IndexHeader is written once when creating a new INDEX.md file.
const IndexHeader = "# Compaction Segment Index\n\n| Segment | File | Timestamp | Messages | Bytes | Keywords |\n|---|---|---|---|---|---|\n"

const (
	archiveHintOpenTag  = "<compaction-archive>"
	archiveHintCloseTag = "</compaction-archive>"
	maxArchiveKeywords  = 8
)

// ArchiveResult describes a written compaction segment on disk.
type ArchiveResult struct {
	Dir         string
	SegmentPath string
	IndexPath   string
	Index       int
	Bytes       int
	Turns       int
	Truncated   bool
	Keywords    []string
}

var (
	keywordRe      = regexp.MustCompile(`[A-Z][A-Za-z0-9_]{3,}|[a-z][a-z0-9_]{5,}`)
	sectionStartRe = regexp.MustCompile(`(?m)^##\s+(?:Progress|Critical Context)\b`)
	h2HeaderRe     = regexp.MustCompile(`(?m)^##\s+`)
)

// keywordStopwords combines Grok Build's 28 compaction stopwords with µPi's
// SUMMARIZATION_PROMPT section headings so INDEX.md keywords capture symbols
// and filenames rather than boilerplate headings.
var keywordStopwords = map[string]struct{}{
	// Grok Build stopwords
	"section": {}, "summary": {}, "current": {}, "work": {},
	"errors": {}, "analysis": {}, "primary": {}, "request": {},
	"intent": {}, "technical": {}, "concepts": {}, "pending": {},
	"problem": {}, "solving": {}, "include": {}, "outline": {},
	"describe": {}, "specific": {}, "messages": {}, "feedback": {},
	"snippet": {}, "snippets": {}, "session": {}, "explicit": {},
	"thorough": {}, "language": {}, "important": {}, "convention": {},
	// µPi section heading stopwords
	"goal": {}, "constraints": {}, "preferences": {}, "progress": {},
	"done": {}, "blocked": {}, "decisions": {}, "steps": {},
	"critical": {}, "context": {}, "none": {}, "files": {},
	"read": {}, "modified": {},
}

// ArchiveDir returns the per-session compaction archive directory (<sessionDir>/compaction/<sessionID>).
// Returns "" if sessionDir or sessionID is empty or sessionID contains path traversal components.
func ArchiveDir(sessionDir, sessionID string) string {
	if sessionDir == "" || sessionID == "" || sessionID == "." || sessionID == ".." {
		return ""
	}
	if strings.ContainsAny(sessionID, "/\\\x00") || strings.Contains(sessionID, "..") {
		return ""
	}
	return filepath.Join(sessionDir, ArchiveDirName, sessionID)
}

// ParseSegmentIndex parses a filename of the form "segment_NNN.md" and returns its
// non-negative numeric index.
func ParseSegmentIndex(name string) (int, bool) {
	if !strings.HasPrefix(name, "segment_") || !strings.HasSuffix(name, ".md") {
		return 0, false
	}
	digits := name[len("segment_") : len(name)-len(".md")]
	if digits == "" {
		return 0, false
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// ExtractKeywords extracts up to 8 deduplicated identifier-shaped tokens from the
// summary's "## Progress" and "## Critical Context" sections (falling back to the
// full summary when neither header is present), excluding common stopwords.
func ExtractKeywords(summary string) []string {
	cleaned := StripArchiveHint(summary)
	scoped := extractScopedSummarySections(cleaned)
	if scoped == "" {
		scoped = cleaned
	}
	matches := keywordRe.FindAllString(scoped, -1)
	seen := make(map[string]struct{}, maxArchiveKeywords)
	out := make([]string, 0, maxArchiveKeywords)
	for _, tok := range matches {
		if _, stop := keywordStopwords[strings.ToLower(tok)]; stop {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
		if len(out) >= maxArchiveKeywords {
			break
		}
	}
	return out
}

// extractScopedSummarySections collects the bodies of "## Progress" and "## Critical Context"
// sections up to the next "## " header. Returns "" when neither header is present.
func extractScopedSummarySections(summary string) string {
	locs := sectionStartRe.FindAllStringIndex(summary, -1)
	if len(locs) == 0 {
		return ""
	}
	var b strings.Builder
	for _, loc := range locs {
		rest := summary[loc[1]:]
		end := len(rest)
		if next := h2HeaderRe.FindStringIndex(rest); next != nil {
			end = next[0]
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(rest[:end])
	}
	return b.String()
}

type archiveStats struct {
	userCount       int
	assistantCount  int
	toolResultCount int
	bashCount       int
	customCount     int
	systemCount     int
	toolCounts      map[string]int
	targetFiles     map[string]struct{}
	toolErrors      int
	verboseBytes    int
}

func collectArchiveStats(messages []agent.AgentMessage, rendered []string) archiveStats {
	st := archiveStats{
		toolCounts:  make(map[string]int),
		targetFiles: make(map[string]struct{}),
	}
	for i, m := range messages {
		if i < len(rendered) {
			st.verboseBytes += len(rendered[i])
		}
		switch {
		case m.User != nil:
			st.userCount++
		case m.Assistant != nil:
			st.assistantCount++
			for _, block := range m.Assistant.Content {
				if call, ok := block.(ai.ToolCall); ok {
					st.toolCounts[call.Name]++
					recordTargetFile(call.Arguments, st.targetFiles)
				}
			}
		case m.ToolResult != nil:
			st.toolResultCount++
			if m.ToolResult.IsError {
				st.toolErrors++
			}
			if m.ToolResult.NestedCalls != nil {
				for _, call := range m.ToolResult.NestedCalls.Calls {
					st.toolCounts[call.Name]++
					recordTargetFile(call.Arguments, st.targetFiles)
				}
			}
		case m.Custom != nil:
			if role, _ := m.Custom["role"].(string); role == agent.RoleBashExecution {
				st.bashCount++
			} else {
				st.customCount++
			}
		case m.System != nil:
			st.systemCount++
		}
	}
	return st
}

func recordTargetFile(args map[string]any, dst map[string]struct{}) {
	for _, key := range [...]string{"path", "file_path", "target_file"} {
		if v, ok := args[key].(string); ok && v != "" {
			dst[v] = struct{}{}
			return
		}
	}
}

func renderSingleMessage(index int, m agent.AgentMessage) string {
	var b strings.Builder
	switch {
	case m.User != nil:
		fmt.Fprintf(&b, "### Message %d (User)\n\n", index)
		writeUserContent(&b, m.User.Content)
	case m.Assistant != nil:
		fmt.Fprintf(&b, "### Message %d (Assistant)\n\n", index)
		writeAssistantContent(&b, m.Assistant.Content)
	case m.ToolResult != nil:
		errTag := ""
		if m.ToolResult.IsError {
			errTag = " [error]"
		}
		fmt.Fprintf(&b, "### Message %d (ToolResult: %s)%s\n\n", index, m.ToolResult.ToolName, errTag)
		writeToolResultContent(&b, m.ToolResult.Content)
	case m.Custom != nil:
		role, _ := m.Custom["role"].(string)
		switch role {
		case agent.RoleBashExecution:
			fmt.Fprintf(&b, "### Message %d (Bash)\n\n", index)
			b.WriteString(bashExecutionToText(m.Custom))
		case agent.RoleBranchSummary:
			fmt.Fprintf(&b, "### Message %d (Custom: branchSummary)\n\n", index)
			summary, _ := m.Custom["summary"].(string)
			b.WriteString(summary)
		case agent.RoleCompactionSummary:
			fmt.Fprintf(&b, "### Message %d (Custom: compactionSummary)\n\n", index)
			summary, _ := m.Custom["summary"].(string)
			b.WriteString(summary)
		default:
			customType, _ := m.Custom["customType"].(string)
			if customType != "" {
				fmt.Fprintf(&b, "### Message %d (Custom: %s)\n\n", index, customType)
			} else {
				fmt.Fprintf(&b, "### Message %d (Custom)\n\n", index)
			}
			writeCustomContent(&b, m.Custom)
		}
	case m.System != nil:
		fmt.Fprintf(&b, "### Message %d (System)\n\n", index)
		switch value := m.System.Content.(type) {
		case ai.SystemText:
			b.WriteString(string(value))
		case ai.SystemTextBlocks:
			for i, blk := range value {
				if i > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(blk.Text)
			}
		}
	default:
		fmt.Fprintf(&b, "### Message %d (Unknown)\n", index)
	}
	return strings.TrimRight(b.String(), "\n")
}

func imagePlaceholder(mimeType string) string {
	if mimeType == "" {
		return "[image: unknown]"
	}
	return "[image: " + mimeType + "]"
}

func writeUserContent(b *strings.Builder, content ai.UserContent) {
	switch value := content.(type) {
	case ai.UserText:
		b.WriteString(string(value))
	case ai.UserContentBlocks:
		for i, block := range value {
			if i > 0 {
				b.WriteByte('\n')
			}
			switch blk := block.(type) {
			case ai.TextContent:
				b.WriteString(blk.Text)
			case ai.ImageContent:
				b.WriteString(imagePlaceholder(blk.MimeType))
			}
		}
	}
}

func writeAssistantContent(b *strings.Builder, blocks []ai.AssistantContentBlock) {
	wrote := false
	for _, block := range blocks {
		switch blk := block.(type) {
		case ai.TextContent:
			if blk.Text == "" {
				continue
			}
			if wrote {
				b.WriteString("\n\n")
			}
			b.WriteString(blk.Text)
			wrote = true
		case ai.ThinkingContent:
			// Omit thinking blocks, matching SerializeConversation.
		case ai.ToolCall:
			if wrote {
				b.WriteString("\n\n")
			}
			fmt.Fprintf(b, "[tool_call: %s]", blk.Name)
			members, _ := blk.ArgumentMembers()
			for _, member := range members {
				fmt.Fprintf(b, "\n- %s: %s", member.Key, member.JSON)
			}
			wrote = true
		}
	}
}

func writeToolResultContent(b *strings.Builder, blocks []ai.ToolResultMessageContent) {
	for i, block := range blocks {
		if i > 0 {
			b.WriteByte('\n')
		}
		switch blk := block.(type) {
		case ai.TextContent:
			// Verbatim text without the 2000-char SerializeConversation truncation.
			b.WriteString(blk.Text)
		case ai.ImageContent:
			b.WriteString(imagePlaceholder(blk.MimeType))
		}
	}
}

func writeCustomContent(b *strings.Builder, custom map[string]any) {
	switch content := custom["content"].(type) {
	case string:
		b.WriteString(content)
		return
	case ai.UserContentBlocks:
		writeUserContent(b, content)
		return
	case []ai.UserContentBlock:
		writeUserContent(b, ai.UserContentBlocks(content))
		return
	case []any:
		for i, raw := range content {
			if i > 0 {
				b.WriteByte('\n')
			}
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch t, _ := m["type"].(string); t {
			case "text":
				text, _ := m["text"].(string)
				b.WriteString(text)
			case "image":
				mimeType, _ := m["mimeType"].(string)
				b.WriteString(imagePlaceholder(mimeType))
			}
		}
		return
	}
	if summary, ok := custom["summary"].(string); ok && summary != "" {
		b.WriteString(summary)
		return
	}
	if raw, err := json.Marshal(custom); err == nil {
		b.Write(raw)
	}
}

func formatTruncationNotice(omitted int) string {
	return fmt.Sprintf("\n\n[... TRUNCATED at %d bytes, %d messages omitted ...]\n", SegmentMaxBytes, omitted)
}

// truncateUTF8 cuts s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// RenderSegmentMarkdown renders displaced pre-compaction messages and their summary
// as a self-contained historical Markdown document capped strictly at SegmentMaxBytes.
func RenderSegmentMarkdown(messages []agent.AgentMessage, summary string, index int, timestamp time.Time) (content string, truncated bool) {
	rendered := make([]string, len(messages))
	for i, m := range messages {
		rendered[i] = renderSingleMessage(i+1, m)
	}
	stats := collectArchiveStats(messages, rendered)

	var prefix strings.Builder
	fmt.Fprintf(&prefix, "# HISTORICAL -- DO NOT EDIT\n")
	fmt.Fprintf(&prefix, "# Record of compaction segment %03d from this session.\n", index)
	fmt.Fprintf(&prefix, "# Use read (or grep/bash) to look up exact details; do not modify.\n\n")

	fmt.Fprintf(&prefix, "## Segment metadata\n\n")
	fmt.Fprintf(&prefix, "- Index: %03d\n", index)
	fmt.Fprintf(&prefix, "- Message count: %d\n", len(messages))
	fmt.Fprintf(&prefix, "- Timestamp: %s\n\n", timestamp.UTC().Format(time.RFC3339))

	fmt.Fprintf(&prefix, "## Turn statistics\n\n")
	fmt.Fprintf(&prefix, "- Roles: User=%d, Assistant=%d, ToolResult=%d, Bash=%d, Custom=%d",
		stats.userCount, stats.assistantCount, stats.toolResultCount, stats.bashCount, stats.customCount)
	if stats.systemCount > 0 {
		fmt.Fprintf(&prefix, ", System=%d", stats.systemCount)
	}
	prefix.WriteByte('\n')

	if len(stats.toolCounts) > 0 {
		type toolCount struct {
			name  string
			count int
		}
		tools := make([]toolCount, 0, len(stats.toolCounts))
		for name, count := range stats.toolCounts {
			tools = append(tools, toolCount{name: name, count: count})
		}
		slices.SortFunc(tools, func(a, b toolCount) int {
			if c := cmp.Compare(b.count, a.count); c != 0 {
				return c
			}
			return cmp.Compare(a.name, b.name)
		})
		parts := make([]string, len(tools))
		for i, tc := range tools {
			parts[i] = fmt.Sprintf("%s (%d)", tc.name, tc.count)
		}
		fmt.Fprintf(&prefix, "- Tools used: %s\n", strings.Join(parts, ", "))
	} else {
		prefix.WriteString("- Tools used: none\n")
	}

	if len(stats.targetFiles) > 0 {
		files := make([]string, 0, len(stats.targetFiles))
		for f := range stats.targetFiles {
			files = append(files, f)
		}
		slices.Sort(files)
		fmt.Fprintf(&prefix, "- Unique target files (%d): %s\n", len(files), strings.Join(files, ", "))
	} else {
		prefix.WriteString("- Unique target files (0): none\n")
	}
	fmt.Fprintf(&prefix, "- Tool errors: %d\n", stats.toolErrors)
	fmt.Fprintf(&prefix, "- Approximate verbose size: %d bytes\n\n", stats.verboseBytes)

	prefix.WriteString("## Summary\n\n")
	trimmedSummary := strings.TrimSpace(StripArchiveHint(summary))
	if trimmedSummary == "" {
		prefix.WriteString("(none)\n\n")
	} else {
		prefix.WriteString(trimmedSummary)
		prefix.WriteString("\n\n")
	}

	prefix.WriteString("## Verbatim messages\n")
	prefixStr := prefix.String()

	// Edge case: even the prefix plus the truncation notice exceeds SegmentMaxBytes.
	allOmittedNotice := formatTruncationNotice(len(messages))
	if len(prefixStr)+len(allOmittedNotice) > SegmentMaxBytes {
		budget := SegmentMaxBytes - len(allOmittedNotice)
		return truncateUTF8(prefixStr, budget) + allOmittedNotice, true
	}

	var out strings.Builder
	out.Grow(min(len(prefixStr)+stats.verboseBytes+len(messages)*2+1, SegmentMaxBytes))
	out.WriteString(prefixStr)

	for i, msgStr := range rendered {
		sep := "\n"
		if i > 0 {
			sep = "\n\n"
		}
		// Reserve room for the truncation notice if any messages remain after i.
		var reserveAfter int
		if i < len(rendered)-1 {
			reserveAfter = len(formatTruncationNotice(len(rendered) - i - 1))
		}
		if out.Len()+len(sep)+len(msgStr)+reserveAfter+1 <= SegmentMaxBytes {
			out.WriteString(sep)
			out.WriteString(msgStr)
			continue
		}
		out.WriteString(formatTruncationNotice(len(rendered) - i))
		return out.String(), true
	}

	out.WriteByte('\n')
	return out.String(), false
}

// RenderIndexRow renders one Markdown table row for INDEX.md.
func RenderIndexRow(index int, turns int, approxBytes int, timestamp time.Time, keywords []string) string {
	kwCol := "-"
	if len(keywords) > 0 {
		quoted := make([]string, len(keywords))
		for i, kw := range keywords {
			quoted[i] = strconv.Quote(strings.ReplaceAll(kw, "|", "/"))
		}
		kwCol = strings.Join(quoted, ", ")
	}
	return fmt.Sprintf("| %03d | segment_%03d.md | %s | %d | %d | %s |\n",
		index, index, timestamp.UTC().Format(time.RFC3339), turns, approxBytes, kwCol)
}

// WriteArchiveSegment writes the next monotonic segment_NNN.md into archiveDir and
// creates or appends a row to INDEX.md.
func WriteArchiveSegment(archiveDir string, messages []agent.AgentMessage, summary string, now time.Time) (ArchiveResult, error) {
	if archiveDir == "" {
		return ArchiveResult{}, errors.New("compaction: empty archive directory")
	}
	if err := os.MkdirAll(archiveDir, 0o700); err != nil {
		return ArchiveResult{}, err
	}
	entries, err := os.ReadDir(archiveDir)
	if err != nil {
		return ArchiveResult{}, err
	}
	maxIndex := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if idx, ok := ParseSegmentIndex(entry.Name()); ok && idx > maxIndex {
			maxIndex = idx
		}
	}
	nextIndex := maxIndex + 1
	nowUTC := now.UTC()

	md, truncated := RenderSegmentMarkdown(messages, summary, nextIndex, nowUTC)
	segPath := filepath.Join(archiveDir, fmt.Sprintf("segment_%03d.md", nextIndex))
	if err := os.WriteFile(segPath, []byte(md), 0o600); err != nil {
		return ArchiveResult{}, err
	}

	keywords := ExtractKeywords(summary)
	indexPath := filepath.Join(archiveDir, ArchiveIndexFile)
	if err := appendArchiveIndexRow(indexPath, RenderIndexRow(nextIndex, len(messages), len(md), nowUTC, keywords)); err != nil {
		return ArchiveResult{}, err
	}

	return ArchiveResult{
		Dir:         archiveDir,
		SegmentPath: segPath,
		IndexPath:   indexPath,
		Index:       nextIndex,
		Bytes:       len(md),
		Turns:       len(messages),
		Truncated:   truncated,
		Keywords:    keywords,
	}, nil
}

func appendArchiveIndexRow(indexPath, row string) (retErr error) {
	f, err := os.OpenFile(indexPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		if _, err := f.WriteString(IndexHeader); err != nil {
			return err
		}
	}
	_, err = f.WriteString(row)
	return err
}

// FormatArchiveHint returns the canonical <compaction-archive> footer appended to a
// compaction summary after its segment has been archived to archiveDir.
func FormatArchiveHint(archiveDir string) string {
	if archiveDir == "" {
		return ""
	}
	segmentsGlob := filepath.Join(archiveDir, "segment_*.md")
	indexPath := filepath.Join(archiveDir, ArchiveIndexFile)
	return "\n\n" + archiveHintOpenTag + "\n" +
		"Pre-compaction verbatim history is archived at " + segmentsGlob + " (index: " + indexPath + "). " +
		"Use read or grep/bash to recover exact code, error messages, or tool outputs if this summary is insufficient. Do not modify these files.\n" +
		archiveHintCloseTag
}

// StripArchiveHint removes any existing line-anchored <compaction-archive>...</compaction-archive>
// blocks from summary so repeated compactions never duplicate the archive pointer while
// preserving inline or unclosed prose mentions of the tag.
func StripArchiveHint(summary string) string {
	s := summary
	for {
		start, end, ok := findArchiveHintBlock(s)
		if !ok {
			break
		}
		before := strings.TrimRight(s[:start], "\n")
		after := strings.TrimLeft(s[end:], "\n")
		switch {
		case before == "":
			s = after
		case after == "":
			s = before
		default:
			s = before + "\n\n" + after
		}
	}
	return s
}

// findArchiveHintBlock locates the first line-anchored </compaction-archive> paired
// with its nearest preceding line-anchored <compaction-archive>\n.
func findArchiveHintBlock(s string) (start, end int, ok bool) {
	openLine := archiveHintOpenTag + "\n"
	searchFrom := 0
	for searchFrom < len(s) {
		rel := strings.Index(s[searchFrom:], archiveHintCloseTag)
		if rel < 0 {
			return 0, 0, false
		}
		closePos := searchFrom + rel
		closeEnd := closePos + len(archiveHintCloseTag)
		searchFrom = closeEnd

		if closePos == 0 || s[closePos-1] != '\n' {
			continue
		}
		if closeEnd < len(s) && s[closeEnd] != '\n' {
			continue
		}

		prefix := s[:closePos]
		openPos := -1
		for endIdx := len(prefix); endIdx >= len(openLine); {
			idx := strings.LastIndex(prefix[:endIdx], openLine)
			if idx < 0 {
				break
			}
			if idx == 0 || prefix[idx-1] == '\n' {
				openPos = idx
				break
			}
			endIdx = idx
		}
		if openPos >= 0 {
			return openPos, closeEnd, true
		}
	}
	return 0, 0, false
}
