package codingagent

import (
	"encoding/json"
	"testing"
)

// redactJsonValue is JSON.parse(JSON.stringify(value)), so each number passes through a double.
func TestBugReportRedactionNormalizesNumbersLikeJSONStringify(t *testing.T) {
	value, err := RedactBugReportJSON(map[string]any{"a": json.Number("-0"), "b": json.Number("1e21"), "c": json.Number("123456789012345678901234567890"), "d": json.Number("1.50"), "e": json.Number("7")})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value)
	if string(encoded) != `{"a":0,"b":1e+21,"c":1.2345678901234568e+29,"d":1.5,"e":7}` {
		t.Fatalf("%s", encoded)
	}
}
