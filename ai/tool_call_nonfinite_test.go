package ai

import (
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/jsnumber"
)

// Pi keeps the Infinity JSON.parse reads for 1e999 (and the -Infinity, NaN and Infinity that partial-json reads) in a tool call's arguments, and every
// serialization, JSON.stringify, writes null. A tool call in memory may therefore hold a non-finite number: the streamed text parses to one, and a Go caller
// may place one. Publishing, observing, cloning, validating and writing such a call never fails.

func nonFiniteArguments() JsonObject {
	return JsonObject{"n": math.Inf(1), "a": []any{math.Inf(-1), math.NaN(), map[string]any{"b": float32(math.Inf(1))}}, "z": math.Copysign(0, -1), "s": "x"}
}

const nonFiniteArgumentsJSON = `{"a":[null,null,{"b":null}],"n":null,"s":"x","z":0}`

func TestNonFiniteArgumentsAreValidCloneAndSerializeAsStringify(t *testing.T) {
	arguments := nonFiniteArguments()
	if err := validateArgumentsValue(map[string]any(arguments)); err != nil {
		t.Fatalf("validateArgumentsValue rejected a non-finite number: %v", err)
	}
	copied := cloneArgumentsValue(map[string]any(arguments)).(map[string]any)
	if got := copied["n"].(float64); !math.IsInf(got, 1) {
		t.Fatalf("clone changed +Inf to %v", got)
	}
	items := copied["a"].([]any)
	if !math.IsInf(items[0].(float64), -1) || !math.IsNaN(items[1].(float64)) || !math.IsInf(float64(items[2].(map[string]any)["b"].(float32)), 1) {
		t.Fatalf("clone changed the nested numbers: %#v", items)
	}
	arguments["n"] = 1.0
	if !math.IsInf(copied["n"].(float64), 1) {
		t.Fatal("the clone shares the source map")
	}

	call := ToolCall{ID: "c", Name: "t", Arguments: nonFiniteArguments()}
	if got, err := call.ArgumentsJSON(); err != nil || string(got) != nonFiniteArgumentsJSON {
		t.Fatalf("ArgumentsJSON = %s, %v; want %s", got, err, nonFiniteArgumentsJSON)
	}
	wantCall := `{"type":"toolCall","id":"c","name":"t","arguments":` + nonFiniteArgumentsJSON + `}`
	if got, err := json.Marshal(call); err != nil || string(got) != wantCall {
		t.Fatalf("json.Marshal(ToolCall) = %s, %v; want %s", got, err, wantCall)
	}
	ordered := ToolCall{ID: "c", Name: "t", Arguments: nonFiniteArguments(), argumentOrder: schemaObjectOrder{"": {"s", "n", "a", "z"}}}
	if got, err := json.Marshal(ordered); err != nil || !strings.Contains(string(got), `"arguments":{"s":"x","n":null,"a":[null,null,{"b":null}],"z":0}`) {
		t.Fatalf("ordered json.Marshal(ToolCall) = %s, %v", got, err)
	}
	message := AssistantMessage{Content: []AssistantContentBlock{call}}
	if got, err := json.Marshal(message); err != nil || !strings.Contains(string(got), `"arguments":`+nonFiniteArgumentsJSON) {
		t.Fatalf("json.Marshal(AssistantMessage) = %s, %v", got, err)
	}
	if got := SafeJsonStringify(map[string]any(nonFiniteArguments())); got != nonFiniteArgumentsJSON {
		t.Fatalf("SafeJsonStringify = %s, want %s", got, nonFiniteArgumentsJSON)
	}
	if members, err := call.ArgumentMembers(); err != nil || members[0].Key != "a" || members[0].JSON != `[null,null,{"b":null}]` {
		t.Fatalf("ArgumentMembers = %v, %v", members, err)
	}
}

// A cell publishes, views and observes a message whose tool call holds a non-finite number: this panicked with "clone validated JSON value".
func TestCellPublishesNonFiniteArguments(t *testing.T) {
	message := &AssistantMessage{Model: "m", Content: []AssistantContentBlock{ToolCall{ID: "c", Name: "t", Arguments: nonFiniteArguments()}}}
	cell := newAssistantMessageCell(message)
	cell.publish(message, assistantMessageReplacements{Content: true})
	view := cell.view()
	for name, observed := range map[string]*AssistantMessage{"Observe": view.Observe(), "ShallowCopy": view.ShallowCopy(), "delivered": view.delivered(), "unpublished": message.Observe()} {
		call := observed.Content[0].(ToolCall)
		if !math.IsInf(call.Arguments["n"].(float64), 1) {
			t.Errorf("%s: n = %v, want +Inf as Pi keeps it in memory", name, call.Arguments["n"])
		}
		if got, err := call.ArgumentsJSON(); err != nil || string(got) != nonFiniteArgumentsJSON {
			t.Errorf("%s: ArgumentsJSON = %s, %v", name, got, err)
		}
	}
}

// streamPieces streams one tool call's argument text, piece by piece, through the provider stream builder and reads every published view, as the stream's
// consumers do. It returns the stringified arguments of each delta's view and of the final message.
func streamPieces(t testing.TB, pieces []string) (partials []string, final string) {
	t.Helper()
	builder := newAssistantStreamBuilder(t.Context(), APIOpenAICompletions, "test", "model")
	runManagedBuilder(builder, func() {
		builder.start()
		builder.toolCallDelta(streamToolCallDelta{index: 0, id: "call_0", name: "tool"})
		for _, piece := range pieces {
			builder.toolCallDelta(streamToolCallDelta{index: 0, argumentsDelta: piece})
			view := builder.publish()
			for _, observed := range []*AssistantMessage{view.Observe(), view.delivered(), view.ShallowCopy()} {
				stringifyToolArguments(t, observed)
			}
			partials = append(partials, stringifyToolArguments(t, view.Observe()))
		}
		builder.endToolCall(0)
		builder.done(StopReasonToolUse, &Usage{}, "")
	})
	return partials, stringifyToolArguments(t, builder.stream.Result())
}

func stringifyToolArguments(t testing.TB, message *AssistantMessage) string {
	t.Helper()
	call := message.Content[0].(ToolCall)
	encoded, err := call.ArgumentsJSON()
	if err != nil {
		t.Fatalf("ArgumentsJSON: %v", err)
	}
	if whole, err := json.Marshal(message); err != nil || !json.Valid(whole) {
		t.Fatalf("json.Marshal(message) = %s, %v", whole, err)
	}
	return string(encoded)
}

// A streamed argument text whose number is out of float64 range reaches the cell as a non-finite number; the turn goes on and writes null.
func TestStreamedNonFiniteArgumentsDoNotPanic(t *testing.T) {
	for _, test := range []struct {
		pieces   []string
		partials []string
		final    string
	}{
		{[]string{`{"n":1e999,`, `"m":2}`}, []string{`{"n":null}`, `{"n":null,"m":2}`}, `{"n":null,"m":2}`},
		{[]string{`{"n":-1e999,"a":[1e999,{"b":1e999}]}`}, []string{`{"n":null,"a":[null,{"b":null}]}`}, `{"n":null,"a":[null,{"b":null}]}`},
		{[]string{`{"n":1e9`, `99,"x":1}`}, []string{`{"n":1000000000}`, `{"n":null,"x":1}`}, `{"n":null,"x":1}`},
		{[]string{`{"n":-0,"u":1e-999}`}, []string{`{"n":0,"u":0}`}, `{"n":0,"u":0}`},
	} {
		partials, final := streamPieces(t, test.pieces)
		if !reflect.DeepEqual(partials, test.partials) || final != test.final {
			t.Errorf("%q: partials %q final %q, want %q %q", test.pieces, partials, final, test.partials, test.final)
		}
	}
}

// numberText is what JSON.stringify writes for the JSON number literal.
func numberText(t testing.TB, literal string) string {
	t.Helper()
	value, err := strconv.ParseFloat(literal, 64)
	if err != nil && !math.IsInf(value, 0) {
		t.Fatalf("ParseFloat(%q): %v", literal, err)
	}
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return "null"
	}
	return jsnumber.String(value)
}

var numberLiteralSeeds = []string{
	"0", "-0", "0.0", "-0.0", "1", "-1", "1e999", "-1e999", "1E999", "1e+999", "1e308", "1.7976931348623157e308", "1.7976931348623159e308", "-1.7976931348623159e308",
	"1e309", "123456789e999999", "1e99999999999999999999", "0e999", "1e-999", "-1e-999", "5e-324", "2e-324", "1e-400", "4.9e-324", "0.000001", "1e21", "1e-7", "100000000000000000000000",
}

// FuzzToolArgumentNumberLiterals streams `{"n":L,...}` split anywhere: no stage panics, every serialization succeeds, and the final arguments hold what JSON.stringify writes for L.
func FuzzToolArgumentNumberLiterals(f *testing.F) {
	for _, literal := range numberLiteralSeeds {
		f.Add(literal, uint8(0))
		f.Add(literal, uint8(7))
	}
	f.Fuzz(func(t *testing.T, literal string, split uint8) {
		if !json.Valid([]byte(literal)) || strings.ContainsAny(literal, " \t\r\n\"[]{},:") || literal == "null" || literal == "true" || literal == "false" {
			t.Skip()
		}
		text := `{"n":` + literal + `,"a":[` + literal + `,{"b":` + literal + `}]}`
		cut := int(split) % (len(text) + 1)
		partials, final := streamPieces(t, []string{text[:cut], text[cut:]})
		want := numberText(t, literal)
		if wantFinal := `{"n":` + want + `,"a":[` + want + `,{"b":` + want + `}]}`; final != wantFinal {
			t.Fatalf("%q split %d: final %s, want %s", literal, cut, final, wantFinal)
		}
		for _, partial := range partials {
			if !json.Valid([]byte(partial)) {
				t.Fatalf("%q split %d: partial %q is not JSON", literal, cut, partial)
			}
		}
		for _, parsed := range []string{text[:cut], text} {
			var call ToolCall
			call.SetStreamingArguments(parsed)
			if _, err := call.ArgumentsJSON(); err != nil {
				t.Fatalf("SetStreamingArguments(%q): %v", parsed, err)
			}
		}
		var call ToolCall
		call.SetFinalArguments(text)
		if got, err := call.ArgumentsJSON(); err != nil || string(got) != final {
			t.Fatalf("SetFinalArguments(%q) = %s, %v; want %s", text, got, err, final)
		}
	})
}

// A non-finite number does not make a faulty tree valid: a cycle or a value with no JSON form is still rejected, and the check for a non-finite number does not follow a cycle.
func TestNonFiniteArgumentsDoNotExcuseOtherFaults(t *testing.T) {
	cycle := map[string]any{"n": math.Inf(1)}
	cycle["self"] = cycle
	if err := validateArgumentsValue(cycle); err == nil {
		t.Error("a cyclic tree was accepted")
	}
	if err := validateArgumentsValue(map[string]any{"n": math.Inf(1), "c": make(chan int)}); err == nil {
		t.Error("a channel was accepted")
	}
	for name, value := range map[string]any{"cycle": cycle, "channel": map[string]any{"n": math.NaN(), "c": make(chan int)}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: cloneArgumentsValue returned a copy", name)
				}
			}()
			cloneArgumentsValue(value)
		}()
	}
	if err := validateJsonValue(map[string]any{"n": math.Inf(1)}); err == nil {
		t.Error("validateJsonValue (tool result details, tool schemas) accepted a non-finite number")
	}
}
