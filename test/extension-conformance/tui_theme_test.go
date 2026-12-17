package extensionconformance

import (
	"strings"
	"testing"
)

// isNode reports whether the running cell is the Node runtime.
func isNode(t *testing.T) bool { return strings.Contains(t.Name(), "/node-") }
