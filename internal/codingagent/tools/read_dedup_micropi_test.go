package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/filetracking"
)

// µPi: guards end-to-end read deduplication (file_unchanged stub), disk/inode mutation invalidation,
// post-edit fresh read, InvalidateHistoryResidency decoupling from HasBeenRead, MICROPI_READ_DEDUP=0,
// StartedEarly/DeferEarlyCommit safety, and Tracker==nil PiG parity.
func TestReadDedupEndToEnd(t *testing.T) {
	ws := t.TempDir()
	target := filepath.Join(ws, "module.go")
	var sb strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&sb, "line %03d: const value_%d = %d\n", i, i, i*10)
	}
	initial := sb.String()
	if err := os.WriteFile(target, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := filetracking.NewTracker()
	rt := &ReadTool{CWD: ws, Tracker: tr}
	et := &EditTool{CWD: ws, Queue: NewFileMutationQueue(), Tracker: tr}

	// 1. First full read returns full content.
	fullArgs, _ := json.Marshal(readParams{Path: "module.go"})
	res1, err := rt.Execute(context.Background(), "", fullArgs, nil)
	if err != nil || res1.IsError {
		t.Fatalf("first read failed: err=%v res=%s", err, res1.Text())
	}
	if !strings.Contains(res1.Text(), "line 060:") {
		t.Fatalf("expected full content on first read, got len=%d", len(res1.Text()))
	}

	// 2. Second identical full read returns compact file_unchanged stub.
	res2, err := rt.Execute(context.Background(), "", fullArgs, nil)
	if err != nil || res2.IsError {
		t.Fatalf("second read failed: err=%v res=%s", err, res2.Text())
	}
	wantStubSub := fmt.Sprintf("File module.go is unchanged since it was last read in this conversation (lines 1-61, %d bytes). Refer to the earlier read result.", len(initial))
	if res2.Text() != wantStubSub {
		t.Fatalf("got stub %q, want %q", res2.Text(), wantStubSub)
	}

	// 3. Ranged read on already-resident full file returns stub with ranged line numbers.
	off, lim := 10.0, 15.0
	rangedArgs, _ := json.Marshal(readParams{Path: "module.go", Offset: &off, Limit: &lim})
	resRange, err := rt.Execute(context.Background(), "", rangedArgs, nil)
	if err != nil || resRange.IsError {
		t.Fatalf("ranged read failed: err=%v res=%s", err, resRange.Text())
	}
	if !strings.Contains(resRange.Text(), "(lines 10-24,") || !strings.Contains(resRange.Text(), "is unchanged since it was last read") {
		t.Fatalf("expected ranged dedup stub (lines 10-24), got %q", resRange.Text())
	}

	// 4. Atomic inode swap with identical size & mtime must NOT produce a stale dedup hit.
	origInfo, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	swapped := strings.Replace(initial, "line 001:", "LINE 001:", 1)
	if len(swapped) != len(initial) {
		t.Fatalf("test invariant: swapped len %d != initial len %d", len(swapped), len(initial))
	}
	tmpPath := filepath.Join(ws, "module.go.tmp")
	if err := os.WriteFile(tmpPath, []byte(swapped), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmpPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		t.Fatal(err)
	}
	resSwap, err := rt.Execute(context.Background(), "", fullArgs, nil)
	if err != nil || resSwap.IsError {
		t.Fatalf("read after inode swap failed: err=%v res=%s", err, resSwap.Text())
	}
	if !strings.Contains(resSwap.Text(), "LINE 001:") {
		t.Fatalf("inode swap must bypass dedup and return fresh content, got %q", resSwap.Text())
	}

	// 5. After InvalidateHistoryResidency(), read returns fresh content AND edit still succeeds (HasBeenRead preserved).
	tr.InvalidateHistoryResidency()
	editArgs, _ := json.Marshal(editParams{
		Path:  "module.go",
		Edits: []editEntry{{OldText: "LINE 001: const value_1 = 10", NewText: "LINE 001: const value_1 = 99"}},
	})
	editRes, err := et.Execute(context.Background(), "", editArgs, nil)
	if err != nil || editRes.IsError {
		t.Fatalf("edit after InvalidateHistoryResidency must succeed (HasBeenRead preserved), got err=%v res=%s", err, editRes.Text())
	}

	// 6. Explicit read immediately after edit must return fresh post-edit content (not pre-edit stub).
	resAfterEdit, err := rt.Execute(context.Background(), "", fullArgs, nil)
	if err != nil || resAfterEdit.IsError {
		t.Fatalf("read after edit failed: err=%v res=%s", err, resAfterEdit.Text())
	}
	if !strings.Contains(resAfterEdit.Text(), "const value_1 = 99") {
		t.Fatalf("read after edit must return fresh content, got %q", resAfterEdit.Text())
	}

	// 7. MICROPI_READ_DEDUP=0 disables dedup.
	t.Setenv("MICROPI_READ_DEDUP", "0")
	resDisabled, err := rt.Execute(context.Background(), "", fullArgs, nil)
	if err != nil || resDisabled.IsError {
		t.Fatalf("read with kill-switch failed: err=%v res=%s", err, resDisabled.Text())
	}
	if !strings.Contains(resDisabled.Text(), "const value_1 = 99") {
		t.Fatalf("expected full content when MICROPI_READ_DEDUP=0, got %q", resDisabled.Text())
	}
	t.Setenv("MICROPI_READ_DEDUP", "")

	// 8. StartedEarly(ctx) must NOT commit dedup residency before DeferEarlyCommit runs.
	earlyPath := filepath.Join(ws, "early.txt")
	if err := os.WriteFile(earlyPath, []byte("early content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	earlyArgs, _ := json.Marshal(readParams{Path: "early.txt"})
	readExecDone := make(chan struct{})
	releaseStream := make(chan struct{})
	var readDoneOnce sync.Once
	signalingRead := &signalingReadTool{
		ReadTool: rt,
		onDone: func(early bool) {
			if early {
				readDoneOnce.Do(func() { close(readExecDone) })
			}
		},
	}
	ag := newEarlyTestAgent(t, func(call int) *ai.AssistantMessageEventStream {
		if call > 1 {
			return stopTurnStream("done")
		}
		stream := ai.NewAssistantMessageEventStream()
		go func() {
			tc := ai.ToolCall{ID: "tc-early-dedup", Name: "read", Arguments: map[string]any{"path": "early.txt"}}
			partial := &ai.AssistantMessage{
				Content:   []ai.AssistantContentBlock{tc},
				Provider:  "faux-tools-early",
				Model:     "faux-1",
				Timestamp: time.Now().UnixMilli(),
			}
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-releaseStream
			final := &ai.AssistantMessage{
				Content:    []ai.AssistantContentBlock{tc},
				Provider:   "faux-tools-early",
				Model:      "faux-1",
				StopReason: ai.StopReasonToolUse,
				Timestamp:  time.Now().UnixMilli(),
			}
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		return stream
	}, signalingRead)
	promptDone := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "read early.txt")
		promptDone <- err
	}()
	select {
	case <-readExecDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for early read execution")
	}
	// Before DoneEvent commits the early read, tracker must NOT have early.txt resident.
	if st, ok := tr.StateTracker().GetTrackedState(earlyPath); ok && st.ResidentInHistory {
		t.Fatal("early read must not mark ResidentInHistory before commit")
	}
	close(releaseStream)
	if err := <-promptDone; err != nil {
		t.Fatalf("early agent send failed: %v", err)
	}
	// After commit, a repeat read must hit dedup.
	afterCommitRes, err := rt.Execute(context.Background(), "", earlyArgs, nil)
	if err != nil || afterCommitRes.IsError {
		t.Fatalf("read after commit failed: err=%v res=%s", err, afterCommitRes.Text())
	}
	if !strings.Contains(afterCommitRes.Text(), "is unchanged since it was last read") {
		t.Fatalf("expected dedup hit after early read commit, got %q", afterCommitRes.Text())
	}

	// 9. PiG parity: Tracker == nil never deduplicates.
	parityRT := &ReadTool{CWD: ws}
	p1, _ := parityRT.Execute(context.Background(), "", fullArgs, nil)
	p2, _ := parityRT.Execute(context.Background(), "", fullArgs, nil)
	if p1.Text() != p2.Text() || strings.Contains(p2.Text(), "is unchanged") {
		t.Fatalf("Tracker==nil must preserve PiG parity without dedup")
	}

	// 10. Content+mtime mutation on same inode misses dedup.
	if err := os.WriteFile(earlyPath, []byte("early content updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(earlyPath, future, future)
	afterMutRes, err := rt.Execute(context.Background(), "", earlyArgs, nil)
	if err != nil || afterMutRes.IsError {
		t.Fatalf("read after mutation failed: err=%v res=%s", err, afterMutRes.Text())
	}
	if !strings.Contains(afterMutRes.Text(), "early content updated") {
		t.Fatalf("mutated file must bypass dedup, got %q", afterMutRes.Text())
	}
}

// µPi: guards against limit=0 aliasing limit=nil (unbounded read to EOF) in readDedupRange so
// 0-line reads never mark ResidentInHistory or produce false file_unchanged stubs.
func TestReadDedupLimitZeroDoesNotAliasUnboundedRead(t *testing.T) {
	ws := t.TempDir()
	target := filepath.Join(ws, "sample.txt")
	var sb strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&sb, "line %02d\n", i)
	}
	if err := os.WriteFile(target, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	zero := 0.0
	off10 := 10.0

	// Case 1: read(path, limit=0) followed by full read(path) must return actual file content.
	t.Run("limit_zero_then_full_read", func(t *testing.T) {
		tr := filetracking.NewTracker()
		rt := &ReadTool{CWD: ws, Tracker: tr}

		argsZero, _ := json.Marshal(readParams{Path: "sample.txt", Limit: &zero})
		resZero, err := rt.Execute(context.Background(), "", argsZero, nil)
		if err != nil || resZero.IsError {
			t.Fatalf("limit=0 read failed: err=%v res=%s", err, resZero.Text())
		}
		if st, ok := tr.StateTracker().GetTrackedState(target); ok && st.ResidentInHistory {
			t.Fatalf("limit=0 read must not mark ResidentInHistory=true")
		}

		argsFull, _ := json.Marshal(readParams{Path: "sample.txt"})
		resFull, err := rt.Execute(context.Background(), "", argsFull, nil)
		if err != nil || resFull.IsError {
			t.Fatalf("full read failed: err=%v res=%s", err, resFull.Text())
		}
		if strings.Contains(resFull.Text(), "is unchanged since it was last read") {
			t.Fatalf("full read after limit=0 must not dedup, got %q", resFull.Text())
		}
		if !strings.Contains(resFull.Text(), "line 01\n") || !strings.Contains(resFull.Text(), "line 50\n") {
			t.Fatalf("expected full file content after limit=0, got %q", resFull.Text())
		}
	})

	// Case 2: read(path, offset=10, limit=0) followed by read(path, offset=10) must return lines 10..EOF.
	t.Run("offset_limit_zero_then_offset_unbounded", func(t *testing.T) {
		tr := filetracking.NewTracker()
		rt := &ReadTool{CWD: ws, Tracker: tr}

		argsOffZero, _ := json.Marshal(readParams{Path: "sample.txt", Offset: &off10, Limit: &zero})
		resOffZero, err := rt.Execute(context.Background(), "", argsOffZero, nil)
		if err != nil || resOffZero.IsError {
			t.Fatalf("offset=10 limit=0 read failed: err=%v res=%s", err, resOffZero.Text())
		}
		if st, ok := tr.StateTracker().GetTrackedState(target); ok && st.ResidentInHistory {
			t.Fatalf("offset=10 limit=0 read must not mark ResidentInHistory=true")
		}

		argsOffUnbounded, _ := json.Marshal(readParams{Path: "sample.txt", Offset: &off10})
		resOffUnbounded, err := rt.Execute(context.Background(), "", argsOffUnbounded, nil)
		if err != nil || resOffUnbounded.IsError {
			t.Fatalf("offset=10 unbounded read failed: err=%v res=%s", err, resOffUnbounded.Text())
		}
		if strings.Contains(resOffUnbounded.Text(), "is unchanged since it was last read") {
			t.Fatalf("unbounded offset read after limit=0 must not dedup, got %q", resOffUnbounded.Text())
		}
		if !strings.Contains(resOffUnbounded.Text(), "line 10\n") || !strings.Contains(resOffUnbounded.Text(), "line 50\n") {
			t.Fatalf("expected lines 10..50 after offset=10 limit=0, got %q", resOffUnbounded.Text())
		}
	})

	// Case 3: full read(path) followed by read(path, offset=10, limit=0) must bypass dedup and return 0-line continuation notice.
	t.Run("full_read_then_offset_limit_zero", func(t *testing.T) {
		tr := filetracking.NewTracker()
		rt := &ReadTool{CWD: ws, Tracker: tr}

		argsFull, _ := json.Marshal(readParams{Path: "sample.txt"})
		if res, err := rt.Execute(context.Background(), "", argsFull, nil); err != nil || res.IsError {
			t.Fatalf("full read failed: err=%v res=%s", err, res.Text())
		}

		argsOffZero, _ := json.Marshal(readParams{Path: "sample.txt", Offset: &off10, Limit: &zero})
		resOffZero, err := rt.Execute(context.Background(), "", argsOffZero, nil)
		if err != nil || resOffZero.IsError {
			t.Fatalf("offset=10 limit=0 read failed: err=%v res=%s", err, resOffZero.Text())
		}
		if strings.Contains(resOffZero.Text(), "is unchanged since it was last read") || strings.Contains(resOffZero.Text(), "(lines 10-51") {
			t.Fatalf("offset=10 limit=0 after full read must bypass dedup, got %q", resOffZero.Text())
		}
		if !strings.Contains(resOffZero.Text(), "Use offset=10 to continue.") {
			t.Fatalf("expected 0-line continuation notice for offset=10 limit=0, got %q", resOffZero.Text())
		}
	})
}

// µPi: empirical measurement of repeat-read byte & estimated token savings across
// 10 files x 500 lines with 40% repeat reads (both full and ranged).
func TestReadDedupEmpiricalSavings(t *testing.T) {
	ws := t.TempDir()
	const numFiles = 10
	const linesPerFile = 500
	paths := make([]string, numFiles)
	for f := range numFiles {
		name := fmt.Sprintf("file_%02d.go", f)
		paths[f] = name
		var sb strings.Builder
		for l := 1; l <= linesPerFile; l++ {
			fmt.Fprintf(&sb, "// file %02d line %04d: func compute_%d_%d(x int) int { return x + %d }\n", f, l, f, l, l)
		}
		if err := os.WriteFile(filepath.Join(ws, name), []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Build workload: 10 initial full reads + 7 repeat reads (~41% repeat rate: 4 full + 3 ranged).
	type req struct {
		path   string
		offset *float64
		limit  *float64
		repeat bool
	}
	off1, lim1 := 100.0, 120.0
	off2, lim2 := 250.0, 100.0
	off3, lim3 := 1.0, 200.0
	var workload []req
	for _, p := range paths {
		workload = append(workload, req{path: p})
	}
	workload = append(workload,
		req{path: paths[0], repeat: true},
		req{path: paths[2], repeat: true},
		req{path: paths[4], repeat: true},
		req{path: paths[6], repeat: true},
		req{path: paths[1], offset: &off1, limit: &lim1, repeat: true},
		req{path: paths[3], offset: &off2, limit: &lim2, repeat: true},
		req{path: paths[5], offset: &off3, limit: &lim3, repeat: true},
	)

	runWorkload := func(dedupEnabled bool) (totalBytes, repeatBytes int) {
		if dedupEnabled {
			t.Setenv("MICROPI_READ_DEDUP", "1")
		} else {
			t.Setenv("MICROPI_READ_DEDUP", "0")
		}
		rt := &ReadTool{CWD: ws, Tracker: filetracking.NewTracker()}
		for _, w := range workload {
			args, _ := json.Marshal(readParams{Path: w.path, Offset: w.offset, Limit: w.limit})
			res, err := rt.Execute(context.Background(), "", args, nil)
			if err != nil || res.IsError {
				t.Fatalf("read %s failed: err=%v res=%s", w.path, err, res.Text())
			}
			n := len(res.Text())
			totalBytes += n
			if w.repeat {
				repeatBytes += n
			}
		}
		return totalBytes, repeatBytes
	}

	baseTotal, baseRepeat := runWorkload(false)
	dedupTotal, dedupRepeat := runWorkload(true)
	repeatReduction := 100.0 * float64(baseRepeat-dedupRepeat) / float64(baseRepeat)
	overallReduction := 100.0 * float64(baseTotal-dedupTotal) / float64(baseTotal)

	t.Logf("EMPIRICAL ReadDedup (10 files x 500 lines, 17 reads, 7 repeats = 41.2%%):")
	t.Logf("  Baseline total: %d bytes (~%d tokens), repeat reads: %d bytes (~%d tokens)",
		baseTotal, baseTotal/4, baseRepeat, baseRepeat/4)
	t.Logf("  Dedup    total: %d bytes (~%d tokens), repeat reads: %d bytes (~%d tokens)",
		dedupTotal, dedupTotal/4, dedupRepeat, dedupRepeat/4)
	t.Logf("  Savings: repeat reads -%.2f%% (%d bytes / ~%d tokens saved), overall -%.2f%%",
		repeatReduction, baseRepeat-dedupRepeat, (baseRepeat-dedupRepeat)/4, overallReduction)

	if repeatReduction < 95.0 {
		t.Fatalf("expected >=95%% repeat-read byte reduction, got %.2f%%", repeatReduction)
	}
}

func BenchmarkReadDedup(b *testing.B) {
	ws := b.TempDir()
	var sb strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&sb, "line %04d: func bench_%d(x int) int { return x * %d }\n", i, i, i)
	}
	if err := os.WriteFile(filepath.Join(ws, "bench.go"), []byte(sb.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	args, _ := json.Marshal(readParams{Path: "bench.go"})

	b.Run("DedupHit", func(b *testing.B) {
		b.Setenv("MICROPI_READ_DEDUP", "1")
		rt := &ReadTool{CWD: ws, Tracker: filetracking.NewTracker()}
		// Prime tracker.
		if _, err := rt.Execute(context.Background(), "", args, nil); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			res, err := rt.Execute(context.Background(), "", args, nil)
			if err != nil || res.IsError {
				b.Fatalf("dedup read failed: %v", err)
			}
		}
	})

	b.Run("DedupDisabled", func(b *testing.B) {
		b.Setenv("MICROPI_READ_DEDUP", "0")
		rt := &ReadTool{CWD: ws, Tracker: filetracking.NewTracker()}
		if _, err := rt.Execute(context.Background(), "", args, nil); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			res, err := rt.Execute(context.Background(), "", args, nil)
			if err != nil || res.IsError {
				b.Fatalf("uncached read failed: %v", err)
			}
		}
	})
}
