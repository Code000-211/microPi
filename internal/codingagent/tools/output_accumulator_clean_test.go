package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// µPi: the shell accumulator cleans what it is given as a terminal would show it, also when an escape sequence or a CRLF is split across chunks.
func TestShellOutputAccumulatorCleansAcrossChunks(t *testing.T) {
	a := newShellOutputAccumulator("pi-test")
	for _, chunk := range []string{"\x1b[3", "1mred\x1b[0m\r", "\nprogress 10%\rprogress 100%\n", "bell\x07 done"} {
		if err := a.Append([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	a.Finish()
	snap := a.Snapshot(true)
	if want := "red\nprogress 100%\nbell done"; snap.Content != want {
		t.Fatalf("content = %q, want %q", snap.Content, want)
	}
	if snap.Truncation.Truncated || snap.HeadLines != 0 {
		t.Fatalf("truncation = %+v head %d", snap.Truncation, snap.HeadLines)
	}
}

// µPi: truncated output keeps its first lines before an omission line and the tail, and the full-output file holds the cleaned output.
func TestShellOutputAccumulatorKeepsTheHeadOfTruncatedOutput(t *testing.T) {
	a := newShellOutputAccumulator("pi-test")
	var want strings.Builder
	for i := 1; i <= 5000; i++ {
		line := fmt.Sprintf("\x1b[32mline %04d\x1b[0m\n", i)
		if err := a.Append([]byte(line)); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&want, "line %04d\n", i)
	}
	a.Finish()
	snap := a.Snapshot(true)
	t.Cleanup(func() { _ = os.Remove(snap.FullOutputPath) })
	if snap.HeadLines != shellHeadLines || !strings.HasPrefix(snap.Content, "line 0001\n") || !strings.Contains(snap.Content, "line 0040\n\n[... ") ||
		strings.Contains(snap.Content, "line 0041\n") || !strings.HasSuffix(snap.Content, "line 5000") {
		t.Fatalf("head %d, content %.120q ... %q", snap.HeadLines, snap.Content, snap.Content[max(0, len(snap.Content)-40):])
	}
	if snap.Truncation.OutputLines-snap.HeadLines+snap.HeadLines > DefaultMaxLinesUpstream || len(snap.Content) > shellMaxBytes+64 {
		t.Fatalf("kept %d lines, %d bytes", snap.Truncation.OutputLines, len(snap.Content))
	}
	if err := a.CloseTempFile(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(snap.FullOutputPath)
	if err != nil || string(data) != want.String() {
		t.Fatalf("full output file: %v, %d bytes, want %d cleaned bytes", err, len(data), want.Len())
	}
}

// µPi: guards Item 1 per-line shaping (>2000 chars) on display buffers while preserving full disk-spill output,
// UTF-8 rune boundaries, head error retention, and the MICROPI_BASH_LINE_SHAPE=0 kill-switch.
func TestShellOutputAccumulatorShapesOverlongLines(t *testing.T) {
	// 100KB minified JS/JSON line (with multibyte runes) inside a multi-line bundler output + trailing error summary.
	header := "Bundling assets...\n"
	minified := "const bundle = \"" + strings.Repeat("αβγ1234567", 10000) + "\";\n"
	trailing := "ERROR: ReferenceError: foo is not defined at line 2\n"
	fullInput := header + minified + trailing

	a := newShellOutputAccumulator("pi-shape-test")
	if err := a.Append([]byte(fullInput)); err != nil {
		t.Fatal(err)
	}
	a.Finish()
	snap := a.Snapshot(true)
	t.Cleanup(func() { _ = os.Remove(snap.FullOutputPath) })
	if err := a.CloseTempFile(); err != nil {
		t.Fatal(err)
	}

	if !utf8.ValidString(snap.Content) {
		t.Fatal("shaped snapshot content contains invalid UTF-8")
	}
	if !strings.Contains(snap.Content, "chars omitted") {
		t.Fatalf("expected line-shaping omission marker in %q", snap.Content[:min(200, len(snap.Content))])
	}
	if !strings.Contains(snap.Content, "const bundle = ") {
		t.Fatalf("expected head of minified line preserved")
	}
	if !strings.Contains(snap.Content, "ReferenceError: foo is not defined") {
		t.Fatalf("expected trailing error summary preserved")
	}
	if strings.Contains(snap.Content, "[... -") {
		t.Fatalf("unexpected negative omitted line count in %q", snap.Content)
	}
	if snap.Truncation.OutputLines > snap.Truncation.TotalLines {
		t.Fatalf("OutputLines=%d > TotalLines=%d", snap.Truncation.OutputLines, snap.Truncation.TotalLines)
	}
	if strings.Count(snap.Content, "ReferenceError: foo is not defined") != 1 {
		t.Fatalf("expected trailing error once (no head/tail duplication), got %d", strings.Count(snap.Content, "ReferenceError: foo is not defined"))
	}
	if !snap.Truncation.Truncated || snap.FullOutputSHA256 == "" {
		t.Fatalf("expected Truncated=true and non-empty FullOutputSHA256, got truncated=%v sha=%q", snap.Truncation.Truncated, snap.FullOutputSHA256)
	}

	// Verify disk spill holds 100% full un-truncated cleaned output.
	diskData, err := os.ReadFile(snap.FullOutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(diskData) != fullInput {
		t.Fatalf("disk spill len=%d, want %d (exact full cleaned output)", len(diskData), len(fullInput))
	}

	// Verify MICROPI_BASH_LINE_SHAPE=0 disables line shaping.
	t.Setenv("MICROPI_BASH_LINE_SHAPE", "0")
	aOff := newShellOutputAccumulator("pi-shape-off")
	if err := aOff.Append([]byte(fullInput)); err != nil {
		t.Fatal(err)
	}
	aOff.Finish()
	snapOff := aOff.Snapshot(true)
	t.Cleanup(func() { _ = os.Remove(snapOff.FullOutputPath) })
	_ = aOff.CloseTempFile()
	if strings.Contains(snapOff.Content, "chars omitted") {
		t.Fatalf("MICROPI_BASH_LINE_SHAPE=0 did not disable line shaping")
	}
	t.Logf("EMPIRICAL_ITEM1_MINIFIED: full_bytes=%d shaped_display_bytes=%d unshaped_display_bytes=%d shaped_head_lines=%d unshaped_head_lines=%d",
		len(fullInput), len(snap.Content), len(snapOff.Content), snap.HeadLines, snapOff.HeadLines)
}

// µPi: empirical test for Item 1 on a 5,000-line build log (compiler error on lines 5-20, summary on 4990-5000)
// and a 500-line log with embedded 15KB JSON blobs.
func TestShellOutputAccumulatorBuildLogAndJSONBlobs(t *testing.T) {
	// 1. 5,000-line build log.
	var buildLog strings.Builder
	for i := 1; i <= 5000; i++ {
		switch {
		case i >= 5 && i <= 20:
			fmt.Fprintf(&buildLog, "src/main.go:%d:12: compiler error: undefined symbol err_%d\n", i, i)
		case i >= 4990:
			fmt.Fprintf(&buildLog, "SUMMARY line %d: FAIL 16 errors\n", i)
		default:
			fmt.Fprintf(&buildLog, "[build] compiling package step %04d ok\n", i)
		}
	}
	a1 := newShellOutputAccumulator("pi-buildlog")
	if err := a1.Append([]byte(buildLog.String())); err != nil {
		t.Fatal(err)
	}
	a1.Finish()
	snap1 := a1.Snapshot(true)
	t.Cleanup(func() { _ = os.Remove(snap1.FullOutputPath) })
	_ = a1.CloseTempFile()
	if !strings.Contains(snap1.Content, "compiler error: undefined symbol err_5") ||
		!strings.Contains(snap1.Content, "compiler error: undefined symbol err_20") ||
		!strings.Contains(snap1.Content, "SUMMARY line 5000: FAIL 16 errors") {
		t.Fatalf("build log lost head errors or tail summary")
	}
	if snap1.HeadLines < 1 {
		t.Fatalf("expected build log HeadLines >= 1 when middle lines are omitted, got %d", snap1.HeadLines)
	}
	if strings.Contains(snap1.Content, "[... -") || snap1.Truncation.OutputLines > snap1.Truncation.TotalLines {
		t.Fatalf("build log invalid omission/lines: outputLines=%d totalLines=%d", snap1.Truncation.OutputLines, snap1.Truncation.TotalLines)
	}

	// 2. 500-line log with 10 embedded 15KB JSON blobs.
	var blobLog strings.Builder
	blob := `{"payload":"` + strings.Repeat("x", 15000) + `"}`
	for i := 1; i <= 500; i++ {
		if i%50 == 0 {
			fmt.Fprintf(&blobLog, "LINE %03d BLOB %s\n", i, blob)
		} else {
			fmt.Fprintf(&blobLog, "LINE %03d normal log entry\n", i)
		}
	}
	a2 := newShellOutputAccumulator("pi-blobs")
	if err := a2.Append([]byte(blobLog.String())); err != nil {
		t.Fatal(err)
	}
	a2.Finish()
	snap2 := a2.Snapshot(true)
	t.Cleanup(func() { _ = os.Remove(snap2.FullOutputPath) })
	_ = a2.CloseTempFile()
	if !strings.Contains(snap2.Content, "LINE 001 normal log entry") ||
		!strings.Contains(snap2.Content, "LINE 500 BLOB") ||
		!strings.Contains(snap2.Content, "chars omitted") {
		t.Fatalf("blob log failed to preserve structure with line shaping")
	}
	if strings.Contains(snap2.Content, "[... -") {
		t.Fatalf("blob log emitted negative omitted line count")
	}
	if snap2.Truncation.OutputLines > snap2.Truncation.TotalLines {
		t.Fatalf("blob log OutputLines=%d > TotalLines=%d", snap2.Truncation.OutputLines, snap2.Truncation.TotalLines)
	}

	t.Setenv("MICROPI_BASH_LINE_SHAPE", "0")
	a2Off := newShellOutputAccumulator("pi-blobs-off")
	_ = a2Off.Append([]byte(blobLog.String()))
	a2Off.Finish()
	snap2Off := a2Off.Snapshot(true)
	t.Cleanup(func() { _ = os.Remove(snap2Off.FullOutputPath) })
	_ = a2Off.CloseTempFile()

	t.Logf("EMPIRICAL_ITEM1_LOGS: buildlog_full=%d buildlog_display=%d bloblog_full=%d bloblog_shaped_display=%d bloblog_unshaped_display=%d bloblog_shaped_lines=%d bloblog_unshaped_lines=%d",
		buildLog.Len(), len(snap1.Content), blobLog.Len(), len(snap2.Content), len(snap2Off.Content), snap2.Truncation.OutputLines, snap2Off.Truncation.OutputLines)
}

// µPi: guards Item 8b streaming full-output SHA-256 digest in OutputSnapshot, BashDetails, and formatShellOutput,
// including mutation past the 32KB truncation window, Pi parity on clean:false, and MICROPI_TRUNCATE_SHA256=0.
func TestShellOutputAccumulatorSHA256(t *testing.T) {
	makePayload := func(midTag string) string {
		var b strings.Builder
		for i := 1; i <= 50; i++ {
			fmt.Fprintf(&b, "head-%04d\n", i)
		}
		// Middle section outside both 8KB head and 24KB tail.
		b.WriteString("MIDDLE_MARKER_" + midTag + "\n")
		for i := 1; i <= 3000; i++ {
			fmt.Fprintf(&b, "tail-line-%04d-padding-padding\n", i)
		}
		return b.String()
	}

	p1 := makePayload("ALPHA")
	p2 := makePayload("BETA!")

	runAcc := func(payload string) (OutputSnapshot, string, *BashDetails) {
		a := newShellOutputAccumulator("pi-sha-test")
		if err := a.Append([]byte(payload)); err != nil {
			t.Fatal(err)
		}
		a.Finish()
		snap := a.Snapshot(true)
		t.Cleanup(func() { _ = os.Remove(snap.FullOutputPath) })
		_ = a.CloseTempFile()
		text, details := formatShellOutput(snap, a.LastLineBytes(), "(no output)")
		return snap, text, details
	}

	snap1, text1, details1 := runAcc(p1)
	snap2, text2, details2 := runAcc(p2)

	wantSum1 := sha256.Sum256([]byte(p1))
	wantHex1 := hex.EncodeToString(wantSum1[:])
	if snap1.FullOutputSHA256 != wantHex1 {
		t.Fatalf("FullOutputSHA256 = %q, want %q", snap1.FullOutputSHA256, wantHex1)
	}
	if details1 == nil || details1.FullOutputSHA256 != wantHex1 {
		t.Fatalf("BashDetails.FullOutputSHA256 = %+v, want %q", details1, wantHex1)
	}
	if snap1.FullOutputSHA256 == snap2.FullOutputSHA256 {
		t.Fatal("mutating output past 32KB truncation window did not change FullOutputSHA256")
	}
	wantTag1 := "(full sha256: " + wantHex1[:16] + ")"
	if !strings.Contains(text1, wantTag1) {
		t.Fatalf("truncated notice missing %q in tail %q", wantTag1, text1[max(0, len(text1)-160):])
	}
	if details2 == nil || !strings.Contains(text2, "(full sha256: "+snap2.FullOutputSHA256[:16]+")") {
		t.Fatalf("second notice missing updated sha256 tag")
	}

	// Verify clean:false (Pi parity path) does NOT compute FullOutputSHA256 or alter the notice string.
	rawAcc := NewOutputAccumulator("pi-raw-sha")
	_ = rawAcc.Append([]byte(p1))
	rawAcc.Finish()
	rawSnap := rawAcc.Snapshot(true)
	t.Cleanup(func() { _ = os.Remove(rawSnap.FullOutputPath) })
	_ = rawAcc.CloseTempFile()
	if rawSnap.FullOutputSHA256 != "" {
		t.Fatalf("clean:false Pi parity path unexpectedly populated FullOutputSHA256: %q", rawSnap.FullOutputSHA256)
	}
	rawText, rawDetails := formatShellOutput(rawSnap, rawAcc.LastLineBytes(), "(no output)")
	if rawDetails != nil && rawDetails.FullOutputSHA256 != "" {
		t.Fatalf("clean:false BashDetails unexpectedly populated FullOutputSHA256: %q", rawDetails.FullOutputSHA256)
	}
	if strings.Contains(rawText, "full sha256:") {
		t.Fatalf("clean:false Pi parity path unexpectedly included full sha256 in notice: %q", rawText[max(0, len(rawText)-160):])
	}

	// Verify MICROPI_TRUNCATE_SHA256=0 suppresses the digest in the notice.
	t.Setenv("MICROPI_TRUNCATE_SHA256", "0")
	textSuppressed, _ := formatShellOutput(snap1, 0, "(no output)")
	if strings.Contains(textSuppressed, "full sha256:") {
		t.Fatalf("MICROPI_TRUNCATE_SHA256=0 did not suppress sha256 in notice")
	}
}

// µPi: guards streaming line shaping for chunked overlong lines (>16 KiB maxOpenLineChars),
// ensuring 1 shaped line <= 2000 runes, single accurate omission marker, valid UTF-8, and exact full output.
func TestShellOutputAccumulatorChunkedOverlongLines(t *testing.T) {
	// 1. 5,000 4-byte UTF-8 runes (20,000 bytes) after 2 header lines, fed in 7-13 byte chunks (splits UTF-8 runes and crosses 16 KiB).
	t.Run("5000_multibyte_tiny_chunks", func(t *testing.T) {
		payload := "hdr1\nhdr2\n" + strings.Repeat("\U00010348", 5000)
		a := newShellOutputAccumulator("pi-chunk-utf8")
		chunkSizes := []int{7, 11, 13, 9}
		for pos, ci := 0, 0; pos < len(payload); ci++ {
			n := chunkSizes[ci%len(chunkSizes)]
			end := min(pos+n, len(payload))
			if err := a.Append([]byte(payload[pos:end])); err != nil {
				t.Fatal(err)
			}
			pos = end
		}
		a.Finish()
		snap := a.Snapshot(true)
		if snap.FullOutputPath != "" {
			t.Cleanup(func() { _ = os.Remove(snap.FullOutputPath) })
		}
		_ = a.CloseTempFile()

		if !utf8.ValidString(snap.Content) {
			t.Fatal("chunked utf8 snapshot contains invalid UTF-8")
		}
		lines := strings.Split(snap.Content, "\n")
		shapedLine := lines[len(lines)-1]
		if gotRunes := utf8.RuneCountInString(shapedLine); gotRunes > shellMaxLineChars {
			t.Fatalf("chunked utf8 shaped line has %d runes, want <= %d", gotRunes, shellMaxLineChars)
		}
		if strings.Count(snap.Content, "chars omitted") != 1 {
			t.Fatalf("expected exactly 1 omission marker, got %d", strings.Count(snap.Content, "chars omitted"))
		}
		if !strings.Contains(snap.Content, "[... 3040 chars omitted ...]") {
			t.Fatalf("expected exact marker [... 3040 chars omitted ...] in %q", snap.Content)
		}
		if strings.Contains(snap.Content, "[... -") {
			t.Fatalf("unexpected negative omitted line count")
		}
		if snap.Truncation.OutputLines > snap.Truncation.TotalLines {
			t.Fatalf("OutputLines=%d > TotalLines=%d", snap.Truncation.OutputLines, snap.Truncation.TotalLines)
		}
		full, err := a.ReadFullOutput(len(payload) + 1024)
		if err != nil {
			t.Fatal(err)
		}
		if full.Content != payload {
			t.Fatalf("ReadFullOutput len=%d, want %d exact payload", len(full.Content), len(payload))
		}
	})

	// 2. 100 KB line inside a multi-line log + trailing error fed in 4 KB pipe chunks (spills to disk).
	t.Run("100kb_4k_chunks", func(t *testing.T) {
		hdr := "build step 1\nbuild step 2\n"
		longLine := "HEAD_" + strings.Repeat("a", 100*1024) + "_TAIL\n"
		errLine := "ERROR: boom\n"
		payload := hdr + longLine + errLine

		a := newShellOutputAccumulator("pi-chunk-100k")
		for pos := 0; pos < len(payload); pos += 4096 {
			end := min(pos+4096, len(payload))
			if err := a.Append([]byte(payload[pos:end])); err != nil {
				t.Fatal(err)
			}
		}
		a.Finish()
		snap := a.Snapshot(true)
		t.Cleanup(func() { _ = os.Remove(snap.FullOutputPath) })
		if err := a.CloseTempFile(); err != nil {
			t.Fatal(err)
		}

		if !utf8.ValidString(snap.Content) {
			t.Fatal("100KB chunked snapshot contains invalid UTF-8")
		}
		var shapedLine string
		for l := range strings.SplitSeq(snap.Content, "\n") {
			if strings.HasPrefix(l, "HEAD_") {
				shapedLine = l
				break
			}
		}
		if shapedLine == "" {
			t.Fatalf("missing HEAD_ shaped line in %q", snap.Content)
		}
		if gotRunes := utf8.RuneCountInString(shapedLine); gotRunes > shellMaxLineChars {
			t.Fatalf("100KB chunked line has %d runes, want <= %d", gotRunes, shellMaxLineChars)
		}
		if strings.Count(snap.Content, "chars omitted") != 1 {
			t.Fatalf("expected exactly 1 omission marker, got %d", strings.Count(snap.Content, "chars omitted"))
		}
		if !strings.HasPrefix(shapedLine, "HEAD_") || !strings.HasSuffix(shapedLine, "_TAIL") {
			t.Fatalf("shaped line lost HEAD_/TAIL anchors: %q", shapedLine[:min(60, len(shapedLine))])
		}
		if strings.Count(snap.Content, "ERROR: boom") != 1 {
			t.Fatalf("expected ERROR: boom exactly once, got %d", strings.Count(snap.Content, "ERROR: boom"))
		}
		if strings.Contains(snap.Content, "[... -") {
			t.Fatalf("unexpected negative omitted line count in %q", snap.Content)
		}
		if snap.Truncation.OutputLines > snap.Truncation.TotalLines {
			t.Fatalf("OutputLines=%d > TotalLines=%d", snap.Truncation.OutputLines, snap.Truncation.TotalLines)
		}
		diskData, err := os.ReadFile(snap.FullOutputPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(diskData) != payload {
			t.Fatalf("disk spill len=%d, want %d exact payload", len(diskData), len(payload))
		}
		wantSum := sha256.Sum256([]byte(payload))
		if snap.FullOutputSHA256 != hex.EncodeToString(wantSum[:]) {
			t.Fatalf("FullOutputSHA256 = %q, want %q", snap.FullOutputSHA256, hex.EncodeToString(wantSum[:]))
		}
	})

	// 3. Single 40 KB line with no trailing newline: mid-stream Snapshot(false) while openLineShaper is active
	// must count the open line and must not poison the post-Finish() Snapshot(true) cache.
	t.Run("40kb_open_line_midstream_snapshot_no_newline", func(t *testing.T) {
		payload := "HEAD_" + strings.Repeat("x", 40*1024) + "_TAIL"
		a := newShellOutputAccumulator("pi-chunk-40k-mid")
		for pos := 0; pos < len(payload); pos += 4096 {
			end := min(pos+4096, len(payload))
			if err := a.Append([]byte(payload[pos:end])); err != nil {
				t.Fatal(err)
			}
		}
		mid := a.Snapshot(false)
		if mid.Truncation.TotalLines != 1 || mid.Truncation.OutputLines != 1 {
			t.Fatalf("mid snapshot: TotalLines=%d OutputLines=%d, want 1 and 1", mid.Truncation.TotalLines, mid.Truncation.OutputLines)
		}
		a.Finish()
		final := a.Snapshot(true)
		if final.FullOutputPath != "" {
			t.Cleanup(func() { _ = os.Remove(final.FullOutputPath) })
		}
		if err := a.CloseTempFile(); err != nil {
			t.Fatal(err)
		}
		if final.Truncation.TotalLines != 1 || final.Truncation.OutputLines != 1 {
			t.Fatalf("final snapshot: TotalLines=%d OutputLines=%d, want 1 and 1", final.Truncation.TotalLines, final.Truncation.OutputLines)
		}
		formatted, _ := formatShellOutput(final, a.LastLineBytes(), "(no output)")
		if strings.Contains(formatted, "lines 0-0 of 0") {
			t.Fatalf("formatted output contains stale lines 0-0 of 0 notice: %q", formatted[max(0, len(formatted)-200):])
		}
	})

	// 4. 50 completed lines + 40 KB open line with no trailing newline: mid-stream and final snapshots
	// must both report TotalLines == 51 and OutputLines <= TotalLines.
	t.Run("50_lines_plus_40kb_open_line_midstream_snapshot", func(t *testing.T) {
		var sb strings.Builder
		for i := 1; i <= 50; i++ {
			fmt.Fprintf(&sb, "line %02d\n", i)
		}
		sb.WriteString("HEAD_")
		sb.WriteString(strings.Repeat("y", 40*1024))
		sb.WriteString("_TAIL")
		payload := sb.String()

		a := newShellOutputAccumulator("pi-chunk-50-40k-mid")
		for pos := 0; pos < len(payload); pos += 4096 {
			end := min(pos+4096, len(payload))
			if err := a.Append([]byte(payload[pos:end])); err != nil {
				t.Fatal(err)
			}
		}
		mid := a.Snapshot(false)
		if mid.Truncation.TotalLines != 51 {
			t.Fatalf("mid snapshot: TotalLines=%d, want 51", mid.Truncation.TotalLines)
		}
		if mid.Truncation.OutputLines > mid.Truncation.TotalLines {
			t.Fatalf("mid snapshot: OutputLines=%d > TotalLines=%d", mid.Truncation.OutputLines, mid.Truncation.TotalLines)
		}
		a.Finish()
		final := a.Snapshot(true)
		if final.FullOutputPath != "" {
			t.Cleanup(func() { _ = os.Remove(final.FullOutputPath) })
		}
		if err := a.CloseTempFile(); err != nil {
			t.Fatal(err)
		}
		if final.Truncation.TotalLines != 51 {
			t.Fatalf("final snapshot: TotalLines=%d, want 51", final.Truncation.TotalLines)
		}
		if final.Truncation.OutputLines > final.Truncation.TotalLines {
			t.Fatalf("final snapshot: OutputLines=%d > TotalLines=%d", final.Truncation.OutputLines, final.Truncation.TotalLines)
		}
	})
}

func BenchmarkShellOutputAccumulatorLineShaping(b *testing.B) {
	minified := []byte("const bundle = \"" + strings.Repeat("abcdef0123", 10000) + "\";\nERROR: failed\n")
	b.Run("shaped", func(b *testing.B) {
		b.Setenv("MICROPI_BASH_LINE_SHAPE", "1")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			a := newShellOutputAccumulator("bench-shaped")
			_ = a.Append(minified)
			a.Finish()
			snap := a.Snapshot(false)
			_ = a.CloseTempFile()
			if snap.FullOutputPath != "" {
				_ = os.Remove(snap.FullOutputPath)
			}
		}
	})
	b.Run("unshaped", func(b *testing.B) {
		b.Setenv("MICROPI_BASH_LINE_SHAPE", "0")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			a := newShellOutputAccumulator("bench-unshaped")
			_ = a.Append(minified)
			a.Finish()
			snap := a.Snapshot(false)
			_ = a.CloseTempFile()
			if snap.FullOutputPath != "" {
				_ = os.Remove(snap.FullOutputPath)
			}
		}
	})
}

func BenchmarkOutputAccumulatorSHA256(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&sb, "line %04d: some typical compiler output message here\n", i)
	}
	payload := []byte(sb.String())
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a := newShellOutputAccumulator("bench-sha")
		_ = a.Append(payload)
		a.Finish()
		snap := a.Snapshot(false)
		_ = a.CloseTempFile()
		if snap.FullOutputPath != "" {
			_ = os.Remove(snap.FullOutputPath)
		}
	}
}
