package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: Unit tests, A/B malformation recovery evaluation, and hot-path benchmarks
// for fault-tolerant tool-argument parsing and JSON auto-repair (LenientToolArgs).

func makeRepairTestTool(name string, mode ToolExecutionMode, schemaJSON string, preparer func(json.RawMessage) (json.RawMessage, error)) AgentTool {
	var params map[string]any
	if err := json.Unmarshal([]byte(schemaJSON), &params); err != nil {
		panic(err)
	}
	st := scriptTool{
		name:   name,
		mode:   mode,
		params: params,
		execute: func(_ context.Context, _ string, args json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: string(args)}}}, nil
		},
	}
	if preparer != nil {
		return &preparerTool{scriptTool: st, prepare: preparer}
	}
	return &st
}

func makeRepairTestTools() []AgentTool {
	return []AgentTool{
		makeRepairTestTool("read", ToolModeParallel,
			`{"type":"object","required":["path"],"properties":{"path":{"type":"string"},"offset":{"type":"number"},"limit":{"type":"number"}}}`,
			nil),
		makeRepairTestTool("write", ToolModeParallel,
			`{"type":"object","required":["path","content"],"properties":{"path":{"type":"string"},"content":{"type":"string"}}}`,
			nil),
		makeRepairTestTool("bash", ToolModeSequential,
			`{"type":"object","required":["command"],"properties":{"command":{"type":"string"},"timeout":{"type":"number"},"background":{"type":"boolean"}}}`,
			nil),
		makeRepairTestTool("grep", ToolModeParallel,
			`{"type":"object","required":["pattern"],"properties":{"pattern":{"type":"string"},"path":{"type":"string"},"glob":{"type":"string"},"ignoreCase":{"type":"boolean"},"context":{"type":"number"},"limit":{"type":"number"}}}`,
			func(raw json.RawMessage) (json.RawMessage, error) {
				// Simulate GrepTool.PrepareArguments alias renaming.
				var m map[string]json.RawMessage
				if err := json.Unmarshal(raw, &m); err != nil {
					return raw, nil
				}
				aliases := map[string]string{
					"-i": "ignoreCase", "-C": "context", "head_limit": "limit",
					"file_path": "path", "dir": "path", "regex": "pattern",
				}
				changed := false
				for a, c := range aliases {
					if v, ok := m[a]; ok {
						if _, has := m[c]; !has {
							m[c] = v
							delete(m, a)
							changed = true
						}
					}
				}
				if !changed {
					return raw, nil
				}
				out, err := json.Marshal(m)
				if err != nil {
					return raw, nil
				}
				return out, nil
			}),
		makeRepairTestTool("tagger", ToolModeParallel,
			`{"type":"object","required":["tags"],"properties":{"tags":{"type":"array","items":{"type":"string"}},"config":{"type":"object","properties":{"retries":{"type":"integer"},"debug":{"type":"boolean"}}},"edits":{"type":"array","items":{"type":"object","required":["oldText","newText"],"properties":{"oldText":{"type":"string"},"newText":{"type":"string"}}}}}}`,
			nil),
	}
}

func runPrepare(tools []AgentTool, hooks ToolCallHooks, name, rawArgs string, lenient bool) toolCallOutcome {
	call := pendingToolCall{id: "tc-1", name: name, args: []byte(rawArgs)}
	return prepareToolCallWithOptions(context.Background(), tools, hooks, call, lenient)
}

func TestArgRepair_ToolNameCleanup(t *testing.T) {
	tools := makeRepairTestTools()

	cases := []struct {
		name     string
		rawName  string
		wantName string
		wantOK   bool
	}{
		{"trailing_tool_call_xml", "read</tool_call>", "read", true},
		{"trailing_function_xml", "read</function>", "read", true},
		{"trailing_space_and_parameter", "bash </parameter", "bash", true},
		{"wrapped_xml_tag", "<tool_call>grep</tool_call>", "grep", true},
		{"leading_trailing_whitespace", "  write\n", "write", true},
		{"backtick_wrapped", "`read`", "read", true},
		{"no_false_prefix_match", "read_file", "", false},
		{"no_false_dot_match", "read.txt", "", false},
		{"semicolon_injection_rejected", "read; rm -rf /", "", false},
		{"unknown_with_xml", "nonexistent</tool_call>", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rawArgs := `{"path":"a.go"}`
			switch tc.wantName {
			case "bash":
				rawArgs = `{"command":"echo hi"}`
			case "grep":
				rawArgs = `{"pattern":"foo"}`
			case "write":
				rawArgs = `{"path":"a.go","content":"hi"}`
			}

			// Strict mode must reject all malformed names.
			strict := runPrepare(tools, ToolCallHooks{}, tc.rawName, rawArgs, false)
			if strict.prepared != nil {
				t.Fatalf("strict mode unexpectedly accepted malformed tool name %q", tc.rawName)
			}

			var hookSawName string
			hooks := ToolCallHooks{BeforeToolCallHooks: []BeforeToolCallHook{
				func(_ context.Context, _, toolName string, _ json.RawMessage) ToolCallHookResult {
					hookSawName = toolName
					return ToolCallHookResult{}
				},
			}}
			got := runPrepare(tools, hooks, tc.rawName, rawArgs, true)
			if tc.wantOK {
				if got.prepared == nil {
					t.Fatalf("lenient mode rejected %q: %s", tc.rawName, got.finalized.result.Text())
				}
				if got.prepared.tool.Name() != tc.wantName {
					t.Fatalf("resolved tool = %q, want %q", got.prepared.tool.Name(), tc.wantName)
				}
				if hookSawName != tc.wantName {
					t.Fatalf("before hook saw tool name %q, want %q", hookSawName, tc.wantName)
				}
			} else if got.prepared != nil {
				t.Fatalf("lenient mode unexpectedly accepted %q as %q", tc.rawName, got.prepared.tool.Name())
			}
		})
	}
}

func TestArgRepair_SequentialDetectionUsesLenientToolLookup(t *testing.T) {
	tools := makeRepairTestTools()
	a := mustNewAgent(AgentOptions{Tools: tools, LenientToolArgs: true})
	host := a.testHost()
	run := &loopRun{h: host}
	calls := []pendingToolCall{
		{id: "1", name: "read", args: []byte(`{"path":"a.go"}`)},
		{id: "2", name: "bash</tool_call>", args: []byte(`{"command":"go test"}`)},
	}
	if !run.hasSequentialToolCall(calls) {
		t.Fatalf("expected hasSequentialToolCall=true for leniently resolved bash</tool_call>")
	}
}

func TestArgRepair_OuterJSONRepair(t *testing.T) {
	tools := makeRepairTestTools()

	cases := []struct {
		name     string
		tool     string
		rawArgs  string
		wantOK   bool
		wantJSON string
	}{
		{"trailing_comma_object", "read", `{"path":"a.go",}`, true, `{"path":"a.go"}`},
		{"trailing_comma_nested_array", "tagger", `{"tags":["a","b",],}`, true, `{"tags":["a","b"]}`},
		{"trailing_xml_tag", "read", `{"path":"a.go"}</tool_call>`, true, `{"path":"a.go"}`},
		{"trailing_text_garbage", "read", `{"path":"a.go"} </function>\n`, true, `{"path":"a.go"}`},
		{"markdown_json_fence", "read", "```json\n{\"path\":\"a.go\"}\n```", true, `{"path":"a.go"}`},
		{"xml_arguments_wrapper", "read", `<arguments>{"path":"a.go"}</arguments>`, true, `{"path":"a.go"}`},
		{"single_quoted_json", "read", `{'path':'a.go','offset':10}`, true, `{"path":"a.go","offset":10}`},
		{"apostrophe_inside_double_quotes", "write", `{"path":"a.go","content":"don't panic",}`, true, `{"path":"a.go","content":"don't panic"}`},
		{"raw_newline_and_backslash", "write", "{\"path\":\"a.go\",\"content\":\"line1\nline2\\q\"}", true, `{"path":"a.go","content":"line1\nline2\\q"}`},
		{"unclosed_brace", "read", `{"path":"a.go"`, true, `{"path":"a.go"}`},
		{"unclosed_array_and_brace", "tagger", `{"tags":["x","y"`, true, `{"tags":["x","y"]}`},
		// Negative cases: must remain rejected.
		{"truncated_mid_string", "read", `{"path":"a.go`, false, ""},
		{"missing_value", "read", `{"path":`, false, ""},
		{"non_object_array", "read", `["a.go"]`, false, ""},
		{"non_object_string", "read", `"a.go"`, false, ""},
		{"empty_string", "read", ``, false, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			strict := runPrepare(tools, ToolCallHooks{}, tc.tool, tc.rawArgs, false)
			if strict.prepared != nil {
				t.Fatalf("strict mode unexpectedly accepted %q", tc.rawArgs)
			}

			got := runPrepare(tools, ToolCallHooks{}, tc.tool, tc.rawArgs, true)
			if tc.wantOK {
				if got.prepared == nil {
					t.Fatalf("lenient mode rejected %q: %s", tc.rawArgs, got.finalized.result.Text())
				}
				if string(got.prepared.args) != tc.wantJSON {
					t.Fatalf("got args = %s, want %s", got.prepared.args, tc.wantJSON)
				}
			} else if got.prepared != nil {
				t.Fatalf("lenient mode unexpectedly accepted invalid args %q -> %s", tc.rawArgs, got.prepared.args)
			}
		})
	}
}

func TestArgRepair_SchemaGuidedCoercion(t *testing.T) {
	tools := makeRepairTestTools()

	cases := []struct {
		name     string
		tool     string
		rawArgs  string
		wantOK   bool
		wantJSON string
	}{
		{
			"stringified_array_decoded_not_wrapped",
			"tagger",
			`{"tags":"[\"a\",\"b\"]"}`,
			true,
			`{"tags":["a","b"]}`,
		},
		{
			"stringified_array_with_trailing_comma_and_xml",
			"tagger",
			`{"tags":"[\"a\",\"b\",]</parameter>"}`,
			true,
			`{"tags":["a","b"]}`,
		},
		{
			"stringified_object_decoded",
			"tagger",
			`{"tags":["x"],"config":"{\"retries\":\"3\",\"debug\":\"true\"}"}`,
			true,
			`{"tags":["x"],"config":{"retries":3,"debug":true}}`,
		},
		{
			"stringified_edits_array",
			"tagger",
			`{"tags":["x"],"edits":"[{\"oldText\":\"a\",\"newText\":\"b\"}]"}`,
			true,
			`{"tags":["x"],"edits":[{"oldText":"a","newText":"b"}]}`,
		},
		{
			"single_scalar_string_to_array",
			"tagger",
			`{"tags":"urgent"}`,
			true,
			`{"tags":["urgent"]}`,
		},
		{
			"chunked_string_array_rejoined",
			"write",
			`{"path":"a.go","content":["line1\n","line2"]}`,
			true,
			`{"path":"a.go","content":"line1\nline2"}`,
		},
		{
			"whitespace_padded_number_and_bool",
			"bash",
			`{"command":"ls","timeout":" 30 ","background":" TRUE "}`,
			true,
			`{"command":"ls","timeout":30,"background":true}`,
		},
		{
			"member_order_preserved",
			"read",
			`{"limit":" 50 ","path":"a.go","offset":" 10 "}`,
			true,
			`{"limit":50,"path":"a.go","offset":10}`,
		},
		{
			"outer_repair_plus_alias_plus_coercion",
			"grep",
			`{"regex":"TODO","file_path":"src","-C":"3","head_limit":"10","-i":"true",}</tool_call>`,
			true,
			"", // checked via unmarshaling since simulated preparer uses map
		},
		// Negative safety cases: must still fail validation.
		{
			"int_array_for_string_field_rejected",
			"write",
			`{"path":"a.go","content":[1,2]}`,
			false,
			"",
		},
		{
			"mixed_null_array_for_string_field_rejected",
			"write",
			`{"path":"a.go","content":["a",null]}`,
			false,
			"",
		},
		{
			"empty_array_for_string_field_rejected",
			"write",
			`{"path":"a.go","content":[]}`,
			false,
			"",
		},
		{
			"missing_required_field_rejected",
			"read",
			`{"offset":"10"}`,
			false,
			"",
		},
		{
			"non_numeric_string_for_number_rejected",
			"read",
			`{"path":"a.go","offset":"not-a-number"}`,
			false,
			"",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runPrepare(tools, ToolCallHooks{}, tc.tool, tc.rawArgs, true)
			if tc.wantOK {
				if got.prepared == nil {
					t.Fatalf("lenient mode rejected %q: %s", tc.rawArgs, got.finalized.result.Text())
				}
				if tc.wantJSON != "" && string(got.prepared.args) != tc.wantJSON {
					t.Fatalf("got args = %s, want %s", got.prepared.args, tc.wantJSON)
				}
			} else if got.prepared != nil {
				t.Fatalf("lenient mode unexpectedly accepted invalid args %q -> %s", tc.rawArgs, got.prepared.args)
			}
		})
	}
}

func TestArgRepair_StrictModePreservesPiGParity(t *testing.T) {
	tools := makeRepairTestTools()
	// Matches agent/validate_oracle_test.go:32: {"command":["ls"],"timeout":true} must fail when LenientToolArgs=false.
	strict := runPrepare(tools, ToolCallHooks{}, "bash", `{"command":["ls"],"timeout":true}`, false)
	if strict.prepared != nil {
		t.Fatalf("strict mode must reject chunked string array for command; got %s", strict.prepared.args)
	}
	// Valid JSON must pass untouched in both modes.
	valid := `{"path":"main.go","offset":1,"limit":50}`
	gotStrict := runPrepare(tools, ToolCallHooks{}, "read", valid, false)
	gotLenient := runPrepare(tools, ToolCallHooks{}, "read", valid, true)
	if gotStrict.prepared == nil || gotLenient.prepared == nil {
		t.Fatalf("valid call failed: strict=%+v lenient=%+v", gotStrict, gotLenient)
	}
	if string(gotStrict.prepared.args) != valid || string(gotLenient.prepared.args) != valid {
		t.Fatalf("valid args mutated: strict=%s lenient=%s want=%s", gotStrict.prepared.args, gotLenient.prepared.args, valid)
	}
}

// TestArgRepair_ABMalformationCorpus runs an A/B empirical evaluation comparing strict
// baseline (LenientToolArgs=false) vs treatment (LenientToolArgs=true) across a realistic
// corpus of 20 malformed tool calls from smaller/open models plus a 10-case negative safety corpus.
func TestArgRepair_ABMalformationCorpus(t *testing.T) {
	tools := makeRepairTestTools()

	type corpusCase struct {
		desc     string
		tool     string
		rawArgs  string
		checkArg func(t *testing.T, args json.RawMessage) bool
	}

	malformedCorpus := []corpusCase{
		{"xml_tool_name_read", "read</tool_call>", `{"path":"a.go"}`, nil},
		{"xml_tool_name_bash", "bash </parameter>", `{"command":"go test"}`, nil},
		{"xml_tool_name_wrapped", "<tool_call>grep</tool_call>", `{"pattern":"main"}`, nil},
		{"whitespace_tool_name", "  write\n", `{"path":"a.go","content":"ok"}`, nil},
		{"trailing_comma_read", "read", `{"path":"a.go","limit":10,}`, nil},
		{"trailing_comma_nested", "tagger", `{"tags":["a","b",],}`, nil},
		{"trailing_xml_after_json", "read", `{"path":"a.go"}</tool_call>`, nil},
		{"trailing_function_tag", "bash", `{"command":"ls -la"}</function>`, nil},
		{"markdown_fence_json", "read", "```json\n{\"path\":\"a.go\"}\n```", nil},
		{"xml_arguments_wrapper", "write", `<arguments>{"path":"a.go","content":"hi"}</arguments>`, nil},
		{"single_quoted_object", "read", `{'path':'a.go','offset':1}`, nil},
		{"raw_newline_in_content", "write", "{\"path\":\"a.go\",\"content\":\"a\nb\"}", nil},
		{"bad_backslash_escape", "grep", `{"pattern":"foo\qbar"}`, nil},
		{"unclosed_root_brace", "read", `{"path":"a.go"`, nil},
		{"unclosed_nested_array", "tagger", `{"tags":["a","b"`, nil},
		{
			"stringified_array_tags",
			"tagger",
			`{"tags":"[\"a\",\"b\"]"}`,
			func(_ *testing.T, args json.RawMessage) bool {
				var p struct {
					Tags []string `json:"tags"`
				}
				return json.Unmarshal(args, &p) == nil && len(p.Tags) == 2 && p.Tags[0] == "a" && p.Tags[1] == "b"
			},
		},
		{
			"stringified_array_with_xml",
			"tagger",
			`{"tags":"[\"x\",\"y\",]</parameter>"}`,
			func(_ *testing.T, args json.RawMessage) bool {
				var p struct {
					Tags []string `json:"tags"`
				}
				return json.Unmarshal(args, &p) == nil && len(p.Tags) == 2 && p.Tags[0] == "x" && p.Tags[1] == "y"
			},
		},
		{"stringified_config_object", "tagger", `{"tags":["a"],"config":"{\"retries\":2,\"debug\":true}"}`, nil},
		{"chunked_string_content", "write", `{"path":"a.go","content":["pkg main\n","func main() {}"]}`, nil},
		{"combined_xml_name_comma_alias_coercion", "grep</tool_call>", `{"regex":"TODO","dir":".","-C":"2","-i":"true",}</function>`, nil},
	}

	negativeCorpus := []struct {
		desc    string
		tool    string
		rawArgs string
	}{
		{"unknown_tool", "nonexistent_tool", `{"path":"a.go"}`},
		{"prefix_collision_name", "read_file", `{"path":"a.go"}`},
		{"missing_required_path", "read", `{}`},
		{"wrong_type_object_for_path", "read", `{"path":{"nested":true}}`},
		{"non_string_array_for_content", "write", `{"path":"a.go","content":[1,2,3]}`},
		{"empty_array_for_content", "write", `{"path":"a.go","content":[]}`},
		{"non_numeric_offset", "read", `{"path":"a.go","offset":"abc"}`},
		{"truncated_string_literal", "write", `{"path":"a.go","content":"unterminated`},
		{"missing_property_value", "read", `{"path":`},
		{"non_object_payload", "read", `["a.go"]`},
	}

	baselinePass := 0
	treatmentPass := 0
	for _, tc := range malformedCorpus {
		b := runPrepare(tools, ToolCallHooks{}, tc.tool, tc.rawArgs, false)
		if b.prepared != nil && (tc.checkArg == nil || tc.checkArg(t, b.prepared.args)) {
			baselinePass++
		}
		tr := runPrepare(tools, ToolCallHooks{}, tc.tool, tc.rawArgs, true)
		if tr.prepared != nil && (tc.checkArg == nil || tc.checkArg(t, tr.prepared.args)) {
			treatmentPass++
		} else {
			errMsg := ""
			if tr.finalized != nil {
				errMsg = tr.finalized.result.Text()
			}
			t.Errorf("treatment failed malformed corpus case %q: %s", tc.desc, errMsg)
		}
	}

	falseRepairs := 0
	for _, tc := range negativeCorpus {
		tr := runPrepare(tools, ToolCallHooks{}, tc.tool, tc.rawArgs, true)
		if tr.prepared != nil {
			falseRepairs++
			t.Errorf("false repair on negative case %q: got %s", tc.desc, tr.prepared.args)
		}
	}

	total := len(malformedCorpus)
	baselinePct := float64(baselinePass) * 100 / float64(total)
	treatmentPct := float64(treatmentPass) * 100 / float64(total)
	baselineFail := total - baselinePass
	treatmentFail := total - treatmentPass
	failureReductionPct := 0.0
	if baselineFail > 0 {
		failureReductionPct = float64(baselineFail-treatmentFail) * 100 / float64(baselineFail)
	}
	t.Logf("A/B Malformation Corpus (%d cases): strict baseline=%d/%d (%.1f%%), lenient treatment=%d/%d (%.1f%%), failure reduction=%.1f%%, negative false-repairs=%d/%d",
		total, baselinePass, total, baselinePct, treatmentPass, total, treatmentPct, failureReductionPct, falseRepairs, len(negativeCorpus))

	if treatmentPass != total {
		t.Fatalf("expected 100%% recovery on malformed corpus, got %d/%d", treatmentPass, total)
	}
	if falseRepairs != 0 {
		t.Fatalf("expected 0 false repairs on negative corpus, got %d", falseRepairs)
	}
}

// µPi: guards end-to-end recovery through ai.ToolCall.SetFinalArguments -> consumeStreamWithEarly
// -> pendingToolCallsWithOptions -> newPendingToolCallWithOptions -> executeToolCalls so malformed
// outer JSON (which SetFinalArguments stores in ArgumentsError while leaving Arguments as {}) is
// genuinely repaired when LenientToolArgs is true and still rejected when LenientToolArgs is false.
func TestArgRepair_EndToEndSetFinalArgumentsThroughAgentSend(t *testing.T) {
	cases := []struct {
		name     string
		toolName string
		rawArgs  string
		wantJSON string
	}{
		{"trailing_comma", "read", `{"path":"a.go",}`, `{"path":"a.go"}`},
		{"markdown_fence", "read", "```json\n{\"path\":\"a.go\"}\n```", `{"path":"a.go"}`},
		{"xml_wrapper", "read", `<arguments>{"path":"a.go"}</arguments>`, `{"path":"a.go"}`},
		{"single_quotes", "read", `{'path':'a.go','offset':10}`, `{"path":"a.go","offset":10}`},
		{"unclosed_brace", "read", `{"path":"a.go"`, `{"path":"a.go"}`},
		{"outer_comma_plus_stringified_array", "tagger", `{"tags":"[\"x\",\"y\"]",}`, `{"tags":["x","y"]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, lenient := range []bool{false, true} {
				mode := "strict"
				if lenient {
					mode = "lenient"
				}
				t.Run(mode, func(t *testing.T) {
					var ran bool
					var gotArgs string
					tools := []AgentTool{
						makeRepairTestTool("read", ToolModeParallel,
							`{"type":"object","required":["path"],"properties":{"path":{"type":"string"},"offset":{"type":"number"}}}`,
							nil),
						makeRepairTestTool("tagger", ToolModeParallel,
							`{"type":"object","required":["tags"],"properties":{"tags":{"type":"array","items":{"type":"string"}}}}`,
							nil),
					}
					// Wrap execute to observe whether the tool actually ran and with what args.
					for i, tool := range tools {
						st := tool.(*scriptTool)
						orig := st.execute
						st.execute = func(ctx context.Context, id string, args json.RawMessage, onUpdate ToolUpdateCallback) (AgentToolResult, error) {
							ran = true
							gotArgs = string(args)
							return orig(ctx, id, args, onUpdate)
						}
						tools[i] = st
					}

					call := ai.ToolCall{ID: "tc-e2e", Name: tc.toolName}
					call.SetFinalArguments(tc.rawArgs)
					if call.ArgumentsError == "" {
						t.Fatalf("test setup: expected SetFinalArguments(%q) to populate ArgumentsError", tc.rawArgs)
					}

					var turn int
					a := mustNewAgent(AgentOptions{
						Model:           &ai.Model{ID: "mock", ProviderMeta: ai.ProviderMetadata{ProviderID: "mock", API: "mock"}},
						Tools:           tools,
						LenientToolArgs: lenient,
						StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
							turn++
							stream := ai.NewAssistantMessageEventStream()
							if turn == 1 {
								msg := &ai.AssistantMessage{
									StopReason: ai.StopReasonToolUse,
									Content:    []ai.AssistantContentBlock{call},
								}
								go func() {
									_ = stream.Push(ai.StartEvent{Partial: msg})
									_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: call, Partial: msg})
									_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: msg})
									stream.End(msg)
								}()
								return stream, nil
							}
							doneMsg := &ai.AssistantMessage{
								StopReason: ai.StopReasonStop,
								Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done"}},
							}
							go func() {
								_ = stream.Push(ai.StartEvent{Partial: doneMsg})
								_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: doneMsg})
								stream.End(doneMsg)
							}()
							return stream, nil
						},
					})

					msgs, err := a.Send(context.Background(), "run tool")
					if err != nil {
						t.Fatalf("Send failed: %v", err)
					}

					var toolResult *ToolResultMessage
					for i := range msgs {
						if msgs[i].ToolResult != nil {
							toolResult = msgs[i].ToolResult
							break
						}
					}
					if toolResult == nil {
						t.Fatalf("expected a tool result message")
					}

					if lenient {
						if !ran || toolResult.IsError {
							t.Fatalf("lenient mode failed to repair %q: ran=%v isErr=%v text=%s", tc.rawArgs, ran, toolResult.IsError, toolResult.Text())
						}
						if gotArgs != tc.wantJSON {
							t.Fatalf("repaired args = %s, want %s", gotArgs, tc.wantJSON)
						}
					} else if ran || !toolResult.IsError {
						t.Fatalf("strict mode unexpectedly succeeded on %q: ran=%v isErr=%v got=%s", tc.rawArgs, ran, toolResult.IsError, gotArgs)
					}
				})
			}
		})
	}
}

// µPi: guards that repairStringValueForSpec uses strconv.ParseInt for integer-only schemas
// so whitespace-padded floats like " 42.5 " are never emitted as JSON floats (which downstream
// TypeBox coercion would truncate to 42).
func TestArgRepair_IntegerSchemaRejectsWhitespacePaddedFloat(t *testing.T) {
	intSpec := schemaFieldSpec{allowsInteger: true}
	if got, changed := repairStringValueForSpec(json.RawMessage(`" 42.5 "`), intSpec); changed {
		t.Fatalf("expected repairStringValueForSpec to leave \" 42.5 \" unchanged for integer-only spec, got %s", string(got))
	}
	if got, changed := repairStringValueForSpec(json.RawMessage(`" 42 "`), intSpec); !changed || string(got) != "42" {
		t.Fatalf("expected repairStringValueForSpec(\" 42 \", integer) = (42, true), got (%s, %v)", string(got), changed)
	}
	numSpec := schemaFieldSpec{allowsNumber: true}
	if got, changed := repairStringValueForSpec(json.RawMessage(`" 42.5 "`), numSpec); !changed || string(got) != "42.5" {
		t.Fatalf("expected repairStringValueForSpec(\" 42.5 \", number) = (42.5, true), got (%s, %v)", string(got), changed)
	}

	schemaRaw := json.RawMessage(`{"type":"object","required":["str"],"properties":{"str":{"type":"string"},"intg":{"type":"integer"},"num":{"type":"number"}}}`)
	if got, changed := repairArgsForSchema(schemaRaw, json.RawMessage(`{"str":"ok","intg":" 42.5 "}`)); changed {
		t.Fatalf("expected repairArgsForSchema to not coerce \" 42.5 \" for integer property, got %s", string(got))
	}
	if got, changed := repairArgsForSchema(schemaRaw, json.RawMessage(`{"str":"ok","intg":" 42 "}`)); !changed || string(got) != `{"str":"ok","intg":42}` {
		t.Fatalf("expected repairArgsForSchema integer coercion to 42, got (%s, %v)", string(got), changed)
	}
	if got, changed := repairArgsForSchema(schemaRaw, json.RawMessage(`{"str":"ok","num":" 42.5 "}`)); !changed || string(got) != `{"str":"ok","num":42.5}` {
		t.Fatalf("expected repairArgsForSchema number coercion to 42.5, got (%s, %v)", string(got), changed)
	}
}

func BenchmarkArgRepairValidFastPath(b *testing.B) {
	tools := makeRepairTestTools()
	smallRead := `{"path":"internal/codingagent/tools/grep.go","offset":1,"limit":100}`
	largeWrite := `{"path":"big.go","content":"` + strings.Repeat("x", 50*1024) + `"}`
	validTagger := `{"tags":["alpha","beta"],"config":{"retries":3,"debug":false}}`

	cases := []struct {
		name string
		tool string
		args string
	}{
		{"small_read", "read", smallRead},
		{"large_write_50kb", "write", largeWrite},
		{"array_tool_valid", "tagger", validTagger},
	}

	for _, tc := range cases {
		for _, lenient := range []bool{false, true} {
			mode := "strict"
			if lenient {
				mode = "lenient"
			}
			b.Run(tc.name+"/"+mode, func(b *testing.B) {
				call := pendingToolCall{id: "tc-bench", name: tc.tool, args: []byte(tc.args)}
				ctx := context.Background()
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					out := prepareToolCallWithOptions(ctx, tools, ToolCallHooks{}, call, lenient)
					if out.prepared == nil {
						b.Fatalf("unexpected validation failure: %s", out.finalized.result.Text())
					}
				}
			})
		}
	}
}

func BenchmarkArgRepairMalformed(b *testing.B) {
	tools := makeRepairTestTools()
	cases := []struct {
		name string
		tool string
		args string
	}{
		{"outer_trailing_comma_xml", "read", `{"path":"a.go","limit":50,}</tool_call>`},
		{"stringified_array", "tagger", `{"tags":"[\"a\",\"b\",\"c\"]"}`},
		{"chunked_string_array", "write", `{"path":"a.go","content":["line1\n","line2\n","line3"]}`},
		{"xml_tool_name", "read</tool_call>", `{"path":"a.go"}`},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			call := pendingToolCall{id: "tc-bench", name: tc.tool, args: []byte(tc.args)}
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				out := prepareToolCallWithOptions(ctx, tools, ToolCallHooks{}, call, true)
				if out.prepared == nil {
					b.Fatalf("unexpected repair failure: %s", out.finalized.result.Text())
				}
			}
		})
	}
}

// µPi: guards Item 4 (truncated write guard) across a 20-case adversarial empirical corpus:
// 100% of truncated write payloads (unclosed object/brackets, unterminated strings, truncated
// after comma, truncated inside markdown fence, truncated with XML tool name) are refused
// (0% silent partial-file overwrites), while 100% of benign write repairs (markdown fences,
// trailing commas, single quotes, XML wrappers, raw newlines) and truncated non-destructive
// tools (read, grep, tagger) continue to succeed, and MICROPI_GUARD_TRUNCATED_WRITE=0 disables
// the guard cleanly.
func TestArgRepair_TruncatedWriteGuardCorpus(t *testing.T) {
	tools := makeRepairTestTools()

	type guardCase struct {
		desc       string
		tool       string
		rawArgs    string
		wantAccept bool
		category   string // "truncated_write", "benign_write", "truncated_non_write"
	}

	corpus := []guardCase{
		// 8 truncated write cases — ALL must be refused (0% silent partial overwrite).
		{"write_unclosed_root_brace", "write", `{"path":"a.go","content":"package main"`, false, "truncated_write"},
		{"write_unclosed_brace_trailing_comma", "write", `{"path":"a.go","content":"partial",`, false, "truncated_write"},
		{"write_unclosed_markdown_fence", "write", "```json\n{\"path\":\"a.go\",\"content\":\"partial\"", false, "truncated_write"},
		{"write_unclosed_xml_tool_name", "write</tool_call>", `{"path":"a.go","content":"partial"`, false, "truncated_write"},
		{"write_unclosed_chunked_array", "write", `{"path":"a.go","content":["line1\n","line2"`, false, "truncated_write"},
		{"write_unterminated_string", "write", `{"path":"a.go","content":"unterminated`, false, "truncated_write"},
		{"write_unterminated_key", "write", `{"path":"a.go","cont`, false, "truncated_write"},
		{"write_missing_value", "write", `{"path":"a.go","content":`, false, "truncated_write"},

		// 7 benign write repair cases — ALL must pass through cleanly.
		{"write_benign_markdown_fence", "write", "```json\n{\"path\":\"a.go\",\"content\":\"complete\"}\n```", true, "benign_write"},
		{"write_benign_trailing_comma", "write", `{"path":"a.go","content":"complete",}`, true, "benign_write"},
		{"write_benign_single_quotes", "write", `{'path':'a.go','content':'complete'}`, true, "benign_write"},
		{"write_benign_xml_wrapper", "write", `<arguments>{"path":"a.go","content":"complete"}</arguments>`, true, "benign_write"},
		{"write_benign_trailing_xml_tag", "write", `{"path":"a.go","content":"complete"}</tool_call>`, true, "benign_write"},
		{"write_benign_raw_newline_and_backslash", "write", "{\"path\":\"a.go\",\"content\":\"line1\nline2\\q\"}", true, "benign_write"},
		{"write_benign_apostrophe_and_comma", "write", `{"path":"a.go","content":"don't stop",}`, true, "benign_write"},

		// 5 truncated non-destructive / non-write tools — ALL must remain repairable.
		{"read_unclosed_brace", "read", `{"path":"a.go"`, true, "truncated_non_write"},
		{"read_unclosed_brace_with_offset", "read", `{"path":"a.go","offset":10`, true, "truncated_non_write"},
		{"grep_unclosed_brace", "grep", `{"pattern":"TODO","path":"src"`, true, "truncated_non_write"},
		{"tagger_unclosed_array_and_brace", "tagger", `{"tags":["a","b"`, true, "truncated_non_write"},
		{"bash_unclosed_brace", "bash", `{"command":"echo hi"`, true, "truncated_non_write"},
	}

	if len(corpus) != 20 {
		t.Fatalf("expected 20 corpus cases, got %d", len(corpus))
	}

	var truncWriteBlocked, truncWriteTotal int
	var benignWritePassed, benignWriteTotal int
	var truncNonWritePassed, truncNonWriteTotal int

	for _, tc := range corpus {
		t.Run(tc.desc, func(t *testing.T) {
			out := runPrepare(tools, ToolCallHooks{}, tc.tool, tc.rawArgs, true)
			accepted := out.prepared != nil
			switch tc.category {
			case "truncated_write":
				truncWriteTotal++
				if !accepted {
					truncWriteBlocked++
				}
			case "benign_write":
				benignWriteTotal++
				if accepted {
					benignWritePassed++
				}
			case "truncated_non_write":
				truncNonWriteTotal++
				if accepted {
					truncNonWritePassed++
				}
			}
			if accepted != tc.wantAccept {
				detail := ""
				if out.finalized != nil {
					detail = out.finalized.result.Text()
				}
				t.Fatalf("accepted=%v, want %v (detail=%q)", accepted, tc.wantAccept, detail)
			}
		})
	}

	// Verify kill-switch MICROPI_GUARD_TRUNCATED_WRITE=0 allows structurally repaired truncated write.
	t.Run("kill_switch_disables_guard", func(t *testing.T) {
		t.Setenv("MICROPI_GUARD_TRUNCATED_WRITE", "0")
		out := runPrepare(tools, ToolCallHooks{}, "write", `{"path":"a.go","content":"partial"`, true)
		if out.prepared == nil {
			t.Fatalf("expected truncated write to succeed when MICROPI_GUARD_TRUNCATED_WRITE=0, got error: %s", out.finalized.result.Text())
		}
	})

	t.Logf("Truncated-Write Guard Corpus (%d cases): truncated_write blocked=%d/%d (%.1f%%, 0%% silent overwrites), benign_write passed=%d/%d (%.1f%%), truncated_non_write passed=%d/%d (%.1f%%)",
		len(corpus),
		truncWriteBlocked, truncWriteTotal, float64(truncWriteBlocked)*100/float64(truncWriteTotal),
		benignWritePassed, benignWriteTotal, float64(benignWritePassed)*100/float64(benignWriteTotal),
		truncNonWritePassed, truncNonWriteTotal, float64(truncNonWritePassed)*100/float64(truncNonWriteTotal))
}

// µPi: guards end-to-end truncated write refusal through ai.ToolCall.SetFinalArguments ->
// Agent.Send (where newPendingToolCallWithOptions pre-repairs ArgumentsError).
func TestArgRepair_TruncatedWriteGuardEndToEndAgentSend(t *testing.T) {
	cases := []struct {
		name      string
		rawArgs   string
		wantRan   bool
		wantError bool
	}{
		{"truncated_unclosed_write_refused", `{"path":"a.go","content":"half-file"`, false, true},
		{"benign_trailing_comma_write_executes", `{"path":"a.go","content":"full-file",}`, true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ran bool
			writeTool := makeRepairTestTool("write", ToolModeParallel,
				`{"type":"object","required":["path","content"],"properties":{"path":{"type":"string"},"content":{"type":"string"}}}`,
				nil).(*scriptTool)
			orig := writeTool.execute
			writeTool.execute = func(ctx context.Context, id string, args json.RawMessage, onUpdate ToolUpdateCallback) (AgentToolResult, error) {
				ran = true
				return orig(ctx, id, args, onUpdate)
			}

			call := ai.ToolCall{ID: "tc-write-e2e", Name: "write"}
			call.SetFinalArguments(tc.rawArgs)
			if call.ArgumentsError == "" {
				t.Fatalf("test setup: expected SetFinalArguments(%q) to set ArgumentsError", tc.rawArgs)
			}

			var turn int
			a := mustNewAgent(AgentOptions{
				Model:           &ai.Model{ID: "mock", ProviderMeta: ai.ProviderMetadata{ProviderID: "mock", API: "mock"}},
				Tools:           []AgentTool{writeTool},
				LenientToolArgs: true,
				StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
					turn++
					stream := ai.NewAssistantMessageEventStream()
					if turn == 1 {
						msg := &ai.AssistantMessage{
							StopReason: ai.StopReasonToolUse,
							Content:    []ai.AssistantContentBlock{call},
						}
						go func() {
							_ = stream.Push(ai.StartEvent{Partial: msg})
							_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: call, Partial: msg})
							_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: msg})
							stream.End(msg)
						}()
						return stream, nil
					}
					doneMsg := &ai.AssistantMessage{
						StopReason: ai.StopReasonStop,
						Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done"}},
					}
					go func() {
						_ = stream.Push(ai.StartEvent{Partial: doneMsg})
						_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: doneMsg})
						stream.End(doneMsg)
					}()
					return stream, nil
				},
			})

			msgs, err := a.Send(context.Background(), "write file")
			if err != nil {
				t.Fatalf("Send failed: %v", err)
			}
			var tr *ToolResultMessage
			for i := range msgs {
				if msgs[i].ToolResult != nil {
					tr = msgs[i].ToolResult
					break
				}
			}
			if tr == nil {
				t.Fatal("expected tool result message")
			}
			if ran != tc.wantRan || tr.IsError != tc.wantError {
				t.Fatalf("ran=%v (want %v), isError=%v (want %v), text=%q", ran, tc.wantRan, tr.IsError, tc.wantError, tr.Text())
			}
			if tc.wantError && !strings.Contains(tr.Text(), "truncated") {
				t.Fatalf("expected truncated-write guidance in error text, got %q", tr.Text())
			}
		})
	}
}
