// Streaming output accumulator for the shell tools.
//
// Mirrors upstream packages/coding-agent/src/core/tools/output-accumulator.ts.
package tools

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/internal/outputfiles"
	pitext "github.com/MichaelKinsy/PiG/internal/text"
	"github.com/MichaelKinsy/PiG/internal/truncate"
	"github.com/MichaelKinsy/PiG/internal/utf8stream"
)

// OutputSnapshot mirrors upstream OutputSnapshot.
type OutputSnapshot struct {
	// Content is the output, or when truncated its head (if kept), an omission line, and its tail.
	Content string
	// Truncation is what Content shows: with a head, its lines and bytes count the head and the tail, not the omission line.
	Truncation     TruncationResult
	FullOutputPath string
	// HeadLines is the number of head lines before the omission line, when the output is truncated and a head is kept.
	HeadLines int
}

// OutputAccumulator incrementally tracks streaming output with bounded
// memory. It decodes chunks with a streaming UTF-8 decoder (so a character
// split across reads survives), keeps only a decoded tail for snapshots, and
// writes the raw bytes to a temp file once the full output must be kept.
// Methods are safe for concurrent use.
type OutputAccumulator struct {
	mu sync.Mutex

	maxLines        int
	maxBytes        int
	maxRollingBytes int
	tempFilePrefix  string
	decoder         utf8stream.Decoder

	// µPi: clean keeps the output as a terminal shows it (no escape sequences or control characters, a line rewritten after a carriage
	// return only as last written); counts, snapshots and the full-output file then all hold the cleaned text. headLineLimit and
	// headByteLimit keep the first lines of truncated output before its tail. Ports microPi's output-accumulator.ts.
	clean         bool
	headLineLimit int
	headByteLimit int
	// pendingANSI is an unfinished escape sequence at the end of the last chunk, openLine the cleaned line not yet ended.
	pendingANSI   string
	openLine      string
	headText      strings.Builder
	headLineCount int
	headFull      bool
	pendingHead   string

	// raw holds the raw bytes until the full-output file exists. Append copies a chunk into it, since the caller's slice is only lent for the call.
	raw []byte
	// tail is the decoded rolling tail as UTF-8 bytes: a chunk is decoded straight onto its end, so appending costs the chunk, not a copy of the tail (a string concatenation copied up to 4 maxBytes per chunk), and a snapshot makes the one string it keeps.
	tail                     []byte
	tailStartsAtLineBoundary bool
	totalRawBytes            int
	totalDecodedBytes        int
	completedLines           int
	totalLines               int
	currentLineBytes         int
	lastCompletedLineBytes   int
	hasOpenLine              bool
	finished                 bool

	tempFilePath   string
	tempFile       *os.File
	tempFileBytes  int
	tempFileFailed bool
	tempFileCapped bool
	// tempWriter coalesces the raw chunks written to tempFile: a syscall per chunk was most of the cost of a small chunk. It is flushed whenever the file is read or its path is handed out (Snapshot, ReadFullOutput) and before the file closes, so the file holds every appended byte whenever anything can see it.
	tempWriter *bufio.Writer

	// snapshot is the last snapshot taken and snapshotBytes the decoded byte count it saw: a snapshot depends only on the decoded output and the file path,
	// so the final update and the tool result share one.
	snapshot      OutputSnapshot
	snapshotBytes int
	hasSnapshot   bool
}

// NewOutputAccumulator mirrors `new OutputAccumulator({ tempFilePrefix })`
// with the default line and byte limits. An empty prefix means "pi-output".
func NewOutputAccumulator(tempFilePrefix string) *OutputAccumulator {
	return newOutputAccumulator(DefaultMaxLinesUpstream, DefaultMaxBytesUpstream, tempFilePrefix)
}

func newOutputAccumulator(maxLines, maxBytes int, tempFilePrefix string) *OutputAccumulator {
	if tempFilePrefix == "" {
		tempFilePrefix = "pi-output"
	}
	return &OutputAccumulator{
		maxLines:                 maxLines,
		maxBytes:                 maxBytes,
		maxRollingBytes:          max(maxBytes*2, 1),
		tempFilePrefix:           tempFilePrefix,
		tailStartsAtLineBoundary: true,
		decoder:                  utf8stream.Decoder{StripBOM: true},
		headFull:                 true,
	}
}

// µPi: what the model gets of a shell command's output: its first lines (the first error) and its end (the summary).
const (
	shellMaxBytes  = 32 * 1024
	shellHeadLines = 40
	shellHeadBytes = 4 * 1024
)

// newShellOutputAccumulator is microPi's shell tool accumulator: cleaned output, at most shellMaxBytes, with the first shellHeadLines lines
// (up to shellHeadBytes) kept before the tail of truncated output.
func newShellOutputAccumulator(tempFilePrefix string) *OutputAccumulator {
	a := newOutputAccumulator(DefaultMaxLinesUpstream, shellMaxBytes, tempFilePrefix)
	a.clean = true
	a.headLineLimit, a.headByteLimit = shellHeadLines, shellHeadBytes
	a.headFull = false
	return a
}

// maxOpenLineChars: an open line longer than this is passed on without waiting for its end; only its last rewrite is kept.
const maxOpenLineChars = 16 * 1024

// collapseCarriageReturns keeps each line as it was last written: CRLF is a newline, text before a lone carriage return was overwritten.
func collapseCarriageReturns(text string) string {
	if !strings.Contains(text, "\r") {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if i < len(lines)-1 {
			line = strings.TrimRight(line, "\r")
		}
		if j := strings.LastIndexByte(line, '\r'); j >= 0 {
			line = line[j+1:]
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

// errAppendAfterFinish is the error output-accumulator.ts:66 throws.
var errAppendAfterFinish = errors.New("Cannot append to a finished output accumulator")

// Append adds a raw output chunk; once Finish has run it fails like upstream's append(), which throws. Append keeps no reference to data: the reader
// lends its read buffer for the call.
//
//perf:hot
func (a *OutputAccumulator) Append(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.finished {
		return errAppendAfterFinish
	}
	if a.clean {
		a.appendCleaned(a.decoder.Decode(data, true), false)
		return nil
	}
	a.totalRawBytes += len(data)
	a.decodeOntoTail(data, true)
	a.store(data)
	return nil
}

// µPi (Pi-Bolt 1.4.0): cap per-command full-output temp files at 256 MiB so runaway commands cannot fill /tmp.
const maxTempFileBytes = 256 << 20

// store keeps data for the full output: in the full-output file once it is needed, else in memory.
func (a *OutputAccumulator) store(data []byte) {
	if a.tempFileFailed {
		return
	}
	if a.tempFile != nil || a.shouldUseTempFile() {
		a.ensureTempFile()
		a.writeTempBytes(data)
	} else {
		a.raw = append(a.raw, data...)
	}
}

func (a *OutputAccumulator) writeTempBytes(data []byte) {
	if a.tempWriter == nil || a.tempFileCapped || len(data) == 0 {
		return
	}
	remaining := maxTempFileBytes - a.tempFileBytes
	if remaining <= 0 {
		a.tempFileCapped = true
		return
	}
	chunk := data
	if len(chunk) > remaining {
		chunk = chunk[:remaining]
		a.tempFileCapped = true
	}
	n, err := a.tempWriter.Write(chunk)
	a.tempFileBytes += n
	if err != nil {
		// µPi (Pi 1.6.1 #10585): stop writing to a full/failing temp file without crashing or dropping truncated output.
		a.tempFileFailed = true
		_ = a.tempFile.Close()
		a.tempFile, a.tempWriter = nil, nil
	}
}

// appendCleaned passes on the complete lines of text (all of it at the end), cleaned, as if the command had printed them.
func (a *OutputAccumulator) appendCleaned(text string, end bool) {
	complete := a.pendingANSI + text
	a.pendingANSI = ""
	if !end {
		complete, a.pendingANSI = SplitIncompleteAnsiSuffix(complete)
	}
	line := a.openLine + pitext.SanitizeBinaryOutput(pitext.StripANSIString(complete))
	ready := ""
	if end {
		ready = strings.TrimRight(line, "\r")
		line = ""
	} else if i := strings.LastIndexByte(line, '\n'); i >= 0 {
		ready, line = line[:i+1], line[i+1:]
	}
	if len(line) > maxOpenLineChars {
		// A line rewritten without end (a progress bar) or very long: keep its last rewrite, or pass it on.
		line = collapseCarriageReturns(strings.TrimRight(line, "\r"))
		if len(line) > maxOpenLineChars {
			ready += line
			line = ""
		}
	}
	a.openLine = line
	ready = collapseCarriageReturns(ready)
	if ready == "" {
		return
	}
	a.totalRawBytes += len(ready)
	a.appendTextOntoTail([]byte(ready))
	a.store([]byte(ready))
}

// appendHead keeps the first complete lines of the output, as many as fit in the head limits.
func (a *OutputAccumulator) appendHead(text []byte) {
	start := 0
	for !a.headFull {
		i := bytes.IndexByte(text[start:], '\n')
		if i < 0 {
			// The rest of a line still open: kept once it ends and fits.
			a.pendingHead += string(text[start:])
			if len(a.pendingHead) > a.headByteLimit {
				a.headFull = true
			}
			return
		}
		line := a.pendingHead + string(text[start:start+i])
		a.pendingHead = ""
		if a.headText.Len()+len(line)+1 > a.headByteLimit {
			a.headFull = true
			return
		}
		a.headText.WriteString(line)
		a.headText.WriteByte('\n')
		a.headLineCount++
		if a.headLineCount >= a.headLineLimit {
			a.headFull = true
		}
		start += i + 1
	}
}

// Finish flushes the decoder; later appends fail.
func (a *OutputAccumulator) Finish() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.finished {
		return
	}
	a.finished = true
	if a.clean {
		a.appendCleaned(a.decoder.Decode(nil, false), true)
	} else {
		a.decodeOntoTail(nil, false)
	}
	if a.shouldUseTempFile() {
		a.ensureTempFile()
	}
}

// Snapshot mirrors upstream snapshot({ persistIfTruncated }). It copies only the kept text, and a snapshot of output that has not changed since the last
// one returns that one.
func (a *OutputAccumulator) Snapshot(persistIfTruncated bool) OutputSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	truncated := a.totalLines > a.maxLines || a.totalDecodedBytes > a.maxBytes
	if persistIfTruncated && truncated {
		a.ensureTempFile()
	}
	a.flushTempFile()
	if a.hasSnapshot && a.snapshotBytes == a.totalDecodedBytes && a.snapshot.FullOutputPath == a.tempFilePath && a.openLine == "" {
		return a.snapshot
	}
	head := ""
	if truncated {
		head = a.headText.String()
	}
	headLines := 0
	if head != "" {
		headLines = a.headLineCount
	}
	text := a.snapshotText()
	if a.openLine != "" {
		// While streaming, a line not yet ended shows as it was last written.
		text = append(append([]byte(nil), text...), collapseCarriageReturns(strings.TrimRight(a.openLine, "\r"))...)
	}
	tr := truncationResult(truncate.TruncateTailBytes(text, max(1, a.maxBytes-len(head)), max(1, a.maxLines-headLines)), a.maxBytes, a.maxLines)
	truncatedBy := ""
	if truncated {
		truncatedBy = tr.TruncatedBy
		if truncatedBy == "" {
			truncatedBy = "lines"
			if a.totalDecodedBytes > a.maxBytes {
				truncatedBy = "bytes"
			}
		}
	}
	tr.Truncated = truncated
	tr.TruncatedBy = truncatedBy
	tr.TotalLines = a.totalLines
	tr.TotalBytes = a.totalDecodedBytes
	if head != "" {
		omitted := a.totalLines - headLines - tr.OutputLines
		content := head + "\n[... " + strconv.Itoa(omitted) + " lines omitted ...]\n\n" + tr.Content
		tr.Content = content
		tr.OutputLines += headLines
		tr.OutputBytes += len(head)
		a.snapshot = OutputSnapshot{Content: content, Truncation: tr, FullOutputPath: a.tempFilePath, HeadLines: headLines}
		a.snapshotBytes, a.hasSnapshot = a.totalDecodedBytes, true
		return a.snapshot
	}
	a.snapshot = OutputSnapshot{Content: tr.Content, Truncation: tr, FullOutputPath: a.tempFilePath}
	a.snapshotBytes, a.hasSnapshot = a.totalDecodedBytes, true
	return a.snapshot
}

// CloseTempFile closes the full-output file, if one was opened.
func (a *OutputAccumulator) CloseTempFile() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tempFile == nil {
		return nil
	}
	f := a.tempFile
	flushErr := a.tempWriter.Flush()
	a.tempFile, a.tempWriter = nil, nil
	if err := f.Close(); err != nil {
		return err
	}
	return flushErr
}

// LastLineBytes mirrors upstream getLastLineBytes.
//
// pig divergence (D153): the size is that of the last line the output counts: the open line, or, when the output
// ends with a newline, the line that newline ended. Upstream returns the bytes after the final newline, so the
// notice for a long last line that ends in a newline reads "line is 0B" (Pi #10015).
func (a *OutputAccumulator) LastLineBytes() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hasOpenLine {
		return a.currentLineBytes
	}
	return a.lastCompletedLineBytes
}

// decodeOntoTail decodes data onto the end of the tail and counts what it added.
func (a *OutputAccumulator) decodeOntoTail(data []byte, stream bool) {
	start := len(a.tail)
	a.tail = a.decoder.AppendDecode(a.tail, data, stream)
	a.countTail(start)
}

// appendTextOntoTail appends already decoded text to the tail and counts it.
func (a *OutputAccumulator) appendTextOntoTail(text []byte) {
	start := len(a.tail)
	a.tail = append(a.tail, text...)
	a.countTail(start)
}

// countTail counts the text the tail gained after start.
func (a *OutputAccumulator) countTail(start int) {
	text := a.tail[start:]
	size := len(text)
	if size == 0 {
		return
	}
	if !a.headFull {
		a.appendHead(text)
	}
	a.totalDecodedBytes += size
	newlines := bytes.Count(text, newline)
	if newlines == 0 {
		a.currentLineBytes += size
		a.hasOpenLine = true
	} else {
		a.completedLines += newlines
		last := bytes.LastIndexByte(text, '\n')
		if newlines == 1 {
			a.lastCompletedLineBytes = a.currentLineBytes + last
		} else {
			a.lastCompletedLineBytes = last - 1 - bytes.LastIndexByte(text[:last], '\n')
		}
		a.currentLineBytes = size - last - 1
		a.hasOpenLine = a.currentLineBytes != 0
	}
	a.totalLines = a.completedLines
	if a.hasOpenLine {
		a.totalLines++
	}
	if len(a.tail) > a.maxRollingBytes*2 {
		a.trimTail()
	}
}

var newline = []byte{'\n'}

func (a *OutputAccumulator) trimTail() {
	buffer := a.tail
	if len(buffer) <= a.maxRollingBytes {
		return
	}
	start := len(buffer) - a.maxRollingBytes
	for start < len(buffer) && buffer[start]&0xc0 == 0x80 {
		start++
	}
	if start != 0 {
		a.tailStartsAtLineBoundary = buffer[start-1] == '\n'
	}
	a.tail = buffer[:copy(buffer, buffer[start:])]
}

// snapshotText is the tail a snapshot truncates: it starts at a line boundary once the tail has been trimmed. The slice aliases the tail.
// Clipping drops the partial first line of the retained tail. When the tail is only the end of one over-long line, that is everything, so the
// unclipped tail is returned instead and the truncation shows the end of that line (Pi 935f0ac0ccfc, #12092).
func (a *OutputAccumulator) snapshotText() []byte {
	tail := a.tail
	if !a.tailStartsAtLineBoundary {
		if i := bytes.IndexByte(tail, '\n'); i >= 0 && i+1 < len(tail) {
			tail = tail[i+1:]
		}
	}
	return tail
}

func (a *OutputAccumulator) shouldUseTempFile() bool {
	return a.totalRawBytes > a.maxBytes || a.totalDecodedBytes > a.maxBytes || a.totalLines > a.maxLines
}

// flushTempFile writes the buffered raw chunks to the full-output file.
func (a *OutputAccumulator) flushTempFile() {
	if a.tempWriter != nil {
		_ = a.tempWriter.Flush()
	}
}

func (a *OutputAccumulator) ensureTempFile() {
	if a.tempFilePath != "" || a.tempFileFailed {
		return
	}
	path, f, err := outputfiles.CreateStream(a.tempFilePrefix, ".log")
	if err != nil {
		// µPi (Pi 1.6.1 #10585): if /tmp is full or unwritable, keep the truncated tail output
		// without exposing a broken temp-file path or retrying open() on every chunk.
		a.tempFileFailed = true
		a.raw = nil
		return
	}
	a.tempFilePath = path
	a.tempFile = f
	a.tempWriter = bufio.NewWriter(f)
	raw := a.raw
	a.raw = nil
	a.writeTempBytes(raw)
}

// EnsureBackgroundLog ensures a backing .log file exists for a backgrounded command and returns its path.
func (a *OutputAccumulator) EnsureBackgroundLog() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureTempFile()
	a.flushTempFile()
	return a.tempFilePath
}

// FullOutput mirrors upstream FullOutput (output-accumulator.ts): the complete
// output for callers that can take more than the display snapshot.
type FullOutput struct {
	Content string
	// Truncated reports whether Content omits part of the output.
	Truncated bool
}

// ReadFullOutput mirrors upstream readFullOutput: the complete output, for
// callers that can take more than the display snapshot. Call it after Finish
// and CloseTempFile. Output longer than maxBytes raw bytes keeps its first and
// last maxBytes/2 bytes around an omission marker. Both halves are cut at
// character boundaries: the head drops an incomplete trailing sequence and the
// tail skips leading continuation bytes. A full-output file that cannot be
// opened or read returns that error, as upstream's promise rejects.
func (a *OutputAccumulator) ReadFullOutput(maxBytes int) (FullOutput, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.flushTempFile()
	if a.tempFilePath == "" {
		decoder := utf8stream.Decoder{StripBOM: true}
		return FullOutput{Content: decoder.Decode(a.raw, false)}, nil
	}
	file, err := os.Open(a.tempFilePath)
	if err != nil {
		return FullOutput{}, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return FullOutput{}, err
	}
	size := info.Size()
	if size <= int64(maxBytes) {
		data, err := io.ReadAll(file)
		if err != nil {
			return FullOutput{}, err
		}
		decoder := utf8stream.Decoder{StripBOM: true}
		return FullOutput{Content: decoder.Decode(data, false)}, nil
	}
	headBytes := maxBytes / 2
	tailBytes := maxBytes - headBytes
	head := make([]byte, headBytes)
	tail := make([]byte, tailBytes)
	if _, err := file.ReadAt(head, 0); err != nil {
		return FullOutput{}, err
	}
	if _, err := file.ReadAt(tail, size-int64(tailBytes)); err != nil {
		return FullOutput{}, err
	}
	headDecoder := utf8stream.Decoder{StripBOM: true}
	headText := headDecoder.Decode(head, true)
	tailStart := 0
	for tailStart < len(tail) && tail[tailStart]&0xc0 == 0x80 {
		tailStart++
	}
	tailDecoder := utf8stream.Decoder{StripBOM: true}
	tailText := tailDecoder.Decode(tail[tailStart:], false)
	omitted := size - int64(headBytes) - int64(tailBytes)
	return FullOutput{Content: headText + "\n\n[... " + strconv.FormatInt(omitted, 10) + " bytes omitted ...]\n\n" + tailText, Truncated: true}, nil
}
