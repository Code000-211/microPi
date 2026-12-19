package evalsuites

// pi: packages/evals/evals/documentation-audit.eval.ts

import (
	"encoding/json"
	"testing"
)

// documentation-audit.eval.ts:15-21 declares the verdict as a union of literals, which TypeBox writes as `anyOf` of `{"type":"string","const":...}`; the object is type, required,
// properties and then the options, and JSON.stringify keeps that order. The Go schema is byte for byte what Pi's TypeBox writes.
func TestSubmitAuditParametersKeepTheirAuthoredOrder(t *testing.T) {
	encoded, err := json.Marshal(submitAudit().Parameters)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"type":"object","required":["verdict","explanation"],"properties":{"verdict":{"anyOf":[{"type":"string","const":"match"},{"type":"string","const":"mismatch"},{"type":"string","const":"inconclusive"}]},"explanation":{"type":"string","minLength":1,"maxLength":2000}},"additionalProperties":false}`
	if string(encoded) != want {
		t.Errorf("submit_documentation_audit parameters\n got: %s\nwant: %s", encoded, want)
	}
}
