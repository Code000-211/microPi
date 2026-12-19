//go:build linux

package nativeplatform

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type nativeTestProcess struct {
	command *exec.Cmd
	output  *bufio.Reader
	stop    func()
}

func startNativeTestProcess(t testing.TB, name string, args, env []string) *nativeTestProcess {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	command := exec.CommandContext(ctx, name, args...)
	command.Env = env
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stderr = os.Stderr
	if err = command.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	process := &nativeTestProcess{command: command, output: bufio.NewReader(stdout)}
	process.stop = sync.OnceFunc(func() { _ = command.Process.Kill(); _ = command.Wait(); cancel() })
	t.Cleanup(process.stop)
	return process
}
func nativeReady(t testing.TB, process *nativeTestProcess) string {
	t.Helper()
	line, err := process.output.ReadString('\n')
	if err != nil {
		t.Fatalf("process readiness: %v", err)
	}
	return strings.TrimSpace(line)
}

type nativeReaderResult struct {
	OK          bool            `json:"ok"`
	Value       json.RawMessage `json:"value,omitempty"`
	Unavailable bool            `json:"unavailable,omitempty"`
	Length      *int            `json:"length,omitempty"`
	Hash        string          `json:"hash,omitempty"`
	Error       string          `json:"error,omitempty"`
}

func readNativeTestClipboard(t *testing.T, method string, env []string) nativeReaderResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	result, err := invokeNativeTestClipboard(ctx, method, env)
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func invokeNativeTestClipboard(ctx context.Context, method string, env []string) (nativeReaderResult, error) {
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNativeX11ReaderFixture$")
	// Race instrumentation's process-exit grace sleep is not clipboard transfer time and must not consume Pi's 3500ms assertion budget.
	command.Env = append(append([]string{}, env...), "PIG_NATIVE_X11_READER="+method, "GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0")
	output, err := command.CombinedOutput()
	if err != nil {
		return nativeReaderResult{}, fmt.Errorf("native reader: %w\n%s", err, output)
	}
	line, rest, ok := bytes.Cut(output, []byte{'\n'})
	if !ok || string(rest) != "PASS\n" {
		return nativeReaderResult{}, fmt.Errorf("unexpected native reader output %q", output)
	}
	var result nativeReaderResult
	if err = json.Unmarshal(line, &result); err != nil {
		return result, err
	}
	return result, nil
}
func writeXclipTest(t testing.TB, env []string, target string, data []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-in", "-t", target)
	command.Env = env
	command.Stdin = bytes.NewReader(data)
	if err := command.Run(); err != nil {
		t.Fatal(err)
	}
}

type nativeAllocationProfile struct{ readAllocated, appendAllocated, inUse int64 }

func nativeClipboardAllocations() nativeAllocationProfile {
	for {
		n, _ := runtime.MemProfile(nil, true)
		records := make([]runtime.MemProfileRecord, n+16)
		n, ok := runtime.MemProfile(records, true)
		if !ok {
			continue
		}
		var result nativeAllocationProfile
		for _, record := range records[:n] {
			frames := runtime.CallersFrames(record.Stack())
			frame, more := frames.Next()
			for strings.HasPrefix(frame.Function, "runtime.") && more {
				frame, more = frames.Next()
			}
			switch {
			case strings.HasSuffix(frame.Function, ".(*x11Clipboard).readProperty"):
				result.readAllocated += record.AllocBytes
				result.inUse += record.InUseBytes()
			case strings.HasSuffix(frame.Function, ".(*x11Property).appendProperty"):
				result.appendAllocated += record.AllocBytes
				result.inUse += record.InUseBytes()
			}
		}
		return result
	}
}

func TestNativeX11CleanupFixture(t *testing.T) {
	content := os.Getenv("PIG_NATIVE_X11_CLEANUP")
	if content == "" {
		return
	}
	runtime.MemProfileRate = 1
	clipboard, err := openX11Clipboard(t.Context(), os.Getenv("DISPLAY"))
	if err != nil {
		t.Fatal(err)
	}
	defer clipboard.close()
	target, err := clipboard.preferredTarget(content == "image")
	if err != nil || target == 0 {
		t.Fatalf("target=%d err=%v", target, err)
	}
	runtime.GC()
	runtime.GC()
	before := nativeClipboardAllocations()
	result, err := clipboard.requestSelection(target)
	if err == nil || result.data != nil || result.items != 0 {
		t.Fatalf("failed selection retained %+v err=%v", result, err)
	}
	runtime.GC()
	runtime.GC()
	after := nativeClipboardAllocations()
	if after.readAllocated-before.readAllocated < 4096 || after.appendAllocated-before.appendAllocated < 4096 {
		t.Fatalf("did not allocate both original 4096-byte receive/accumulation buffers: before=%+v after=%+v", before, after)
	}
	if after.inUse != 0 {
		t.Fatalf("private clipboard bytes retained after invalid metadata: %d", after.inUse)
	}
	fmt.Println("clean")
}
