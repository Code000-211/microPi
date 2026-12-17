//go:build unix

package env

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/jsstring"
)

// TestWatchWindowHoldsTheSetOfPathsOfAChange: how a change's paths are split into events depends on where a poll falls among its
// operations, so a window holds each path once, however many events reported it, and ends at the sentinel's event.
func TestWatchWindowHoldsTheSetOfPathsOfAChange(t *testing.T) {
	const root = "/r"
	for _, test := range []struct {
		name     string
		touched  []string
		reported []string
		events   [][]string
		want     []string
		// ended is the number of events the window takes before its sentinel arrives.
		ended int
	}{
		{
			name:    "a file seen empty, then written",
			touched: []string{"/r/staging/n2"},
			events:  [][]string{{"/r/staging/n2"}, {"/r/staging/n2", "/r/watched/zz-sentinel-1"}},
			want:    []string{"{ROOT}/staging/n2"},
			ended:   2,
		},
		{
			name:    "a touched file two events reported",
			touched: []string{"/r/watched/a.txt"},
			events:  [][]string{{"/r/watched/a.txt"}, {"/r/watched/a.txt"}, {"/r/watched/zz-sentinel-1"}},
			want:    []string{"{ROOT}/watched/a.txt"},
			ended:   3,
		},
		{
			name: "a rename scanned from one target and then the other",
			events: [][]string{
				{"/r/staging/tree/inner/x2", "/r/staging/tree/x1"},
				{"/r/staging/tree", "/r/watched/tree2", "/r/watched/zz-sentinel-1"},
			},
			want:  []string{"{ROOT}/staging/tree", "{ROOT}/staging/tree/inner/x2", "{ROOT}/staging/tree/x1", "{ROOT}/watched/tree2"},
			ended: 2,
		},
		{
			name:     "the re-report of an earlier window is not this window's",
			reported: []string{"/r/watched/b"},
			events:   [][]string{{"/r/watched/b", "/r/watched/zz-sentinel-0"}, {"/r/watched/c", "/r/watched/zz-sentinel-1"}},
			want:     []string{"{ROOT}/watched/c"},
			ended:    2,
		},
		{
			name:     "a touched path an earlier window reported is this window's again",
			touched:  []string{"/r/watched/b"},
			reported: []string{"/r/watched/b"},
			events:   [][]string{{"/r/watched/b", "/r/watched/zz-sentinel-1"}},
			want:     []string{"{ROOT}/watched/b"},
			ended:    1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			toSet := func(names []string) map[string]bool {
				set := map[string]bool{}
				for _, name := range names {
					set[name] = true
				}
				return set
			}
			window := newWatchWindow("/r/watched/zz-sentinel-1", toSet(test.touched), toSet(test.reported))
			taken := 0
			for _, event := range test.events {
				taken++
				if window.add(event) {
					break
				}
			}
			if taken != test.ended {
				t.Fatalf("the window ended after %d events, want %d", taken, test.ended)
			}
			if got := window.paths(root); !slices.Equal(got, test.want) {
				t.Fatalf("window = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInJavaScriptOrderIsUTF16CodeUnitOrder(t *testing.T) {
	for _, test := range []struct {
		name  string
		paths []string
		want  bool
	}{
		{"no paths", nil, true},
		{"one path", []string{"/r/a"}, true},
		{"sorted", []string{"/r/a", "/r/a/b", "/r/b"}, true},
		{"a prefix first", []string{"/r/staging/tree", "/r/staging/tree/inner"}, true},
		{"a child before its directory", []string{"/r/staging/tree/inner", "/r/staging/tree"}, false},
		{"two events joined", []string{"/r/staging/tree/inner/x2", "/r/staging/tree", "/r/staging/tree/inner"}, false},
		// U+1F600 is the surrogate pair D83D DE00 and U+FF5E one unit: UTF-16 puts the astral character first, UTF-8 bytes last.
		{"an astral character before U+FF5E", []string{"/r/\U0001F600", "/r/\uFF5E"}, true},
		{"U+FF5E before an astral character", []string{"/r/\uFF5E", "/r/\U0001F600"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := inJavaScriptOrder(test.paths); got != test.want {
				t.Fatalf("inJavaScriptOrder(%q) = %v, want %v", test.paths, got, test.want)
			}
		})
	}
}

type watchWindow struct {
	sentinel string
	// touched is what the change made differ, and reported is every path an earlier window of this watch reported.
	touched, reported map[string]bool
	seen              map[string]bool
}

func newWatchWindow(sentinel string, touched, reported map[string]bool) *watchWindow {
	return &watchWindow{sentinel: sentinel, touched: touched, reported: reported, seen: map[string]bool{}}
}

// add takes the paths of one change event and reports whether the window's sentinel was among them.
func (w *watchWindow) add(batch []string) (ended bool) {
	for _, name := range batch {
		switch {
		case name == w.sentinel:
			ended = true
		case oldSentinel.MatchString(name), w.reported[name] && !w.touched[name]:
		default:
			w.seen[name] = true
			w.reported[name] = true
		}
	}
	return ended
}

// paths is the window's set of paths, root replaced by {ROOT}, sorted.
func (w *watchWindow) paths(root string) []string {
	names := make([]string, 0, len(w.seen))
	for name := range w.seen {
		names = append(names, strings.ReplaceAll(name, root, "{ROOT}"))
	}
	slices.SortFunc(names, compareUTF16)
	return names
}

// compareUTF16 orders strings by UTF-16 code unit, as JavaScript's default sort does.
func compareUTF16(a, b string) int {
	return slices.Compare(jsstring.ToUTF16(a), jsstring.ToUTF16(b))
}

// inJavaScriptOrder reports whether paths are in the order Pi's daemon sorts the paths of one event.
func inJavaScriptOrder(paths []string) bool {
	return slices.IsSortedFunc(paths, compareUTF16)
}

var oldSentinel = regexp.MustCompile(`/watched/zz-sentinel-\d+$`)
