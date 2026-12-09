package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/orderedjson"
)

// µPi: Fault-tolerant tool-argument parsing and JSON auto-repair.
// Opt-in via AgentOptions.LenientToolArgs / AgentLoopConfig.LenientToolArgs (default false
// in agent/ to preserve PiG oracle parity; enabled by default in coding.Session).

// µPi: error returned when a write call's outer JSON was auto-repaired from truncated input.
const truncatedWriteErrorMessage = `Tool call "write" was not executed: its JSON arguments appeared truncated (unclosed braces/brackets were auto-repaired), which could silently overwrite the file with partial content. Re-issue the write call with complete, properly closed JSON arguments.`

// µPi: guardTruncatedWriteEnabled reports whether auto-repaired truncated write calls
// should be refused instead of silently overwriting a file with partial content.
// Enabled by default when LenientToolArgs is active; disable via MICROPI_GUARD_TRUNCATED_WRITE=0
// or PI_GUARD_TRUNCATED_WRITE=0.
func guardTruncatedWriteEnabled() bool {
	return os.Getenv("MICROPI_GUARD_TRUNCATED_WRITE") != "0" && os.Getenv("PI_GUARD_TRUNCATED_WRITE") != "0"
}

// findToolLenient strips trailing XML/tag/whitespace artifacts from a malformed tool name
// (e.g. "read</tool_call>", "bash </parameter", "<tool_call>grep</tool_call>") and returns
// the matching registered tool only if the cleaned name uniquely matches one tool.
func findToolLenient(tools []AgentTool, name string) AgentTool {
	cleaned, ok := cleanToolName(name)
	if !ok {
		return nil
	}
	var match AgentTool
	for _, t := range tools {
		if t.Name() == cleaned {
			if match != nil {
				return nil
			}
			match = t
		}
	}
	return match
}

// cleanToolName extracts a leading tool identifier when name carries surrounding whitespace
// or trailing XML/tag/punctuation artifacts. It never truncates a normal identifier such as
// "read_file" into "read".
func cleanToolName(name string) (string, bool) {
	trimmed := strings.TrimSpace(name)
	trimmed = strings.Trim(trimmed, "`'\"")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return "", false
	}
	// Strip a leading XML wrapper tag like "<tool_call>read</tool_call>".
	if strings.HasPrefix(trimmed, "<") {
		if end := strings.IndexByte(trimmed, '>'); end > 0 && end+1 < len(trimmed) {
			trimmed = strings.TrimSpace(trimmed[end+1:])
		}
	}
	if len(trimmed) == 0 || !isToolIdentStart(trimmed[0]) {
		return "", false
	}
	i := 1
	for i < len(trimmed) && isToolIdentChar(trimmed[i]) {
		i++
	}
	ident := trimmed[:i]
	rest := trimmed[i:]
	if rest != "" {
		// µPi: only strip when the suffix begins with an XML/tag or benign delimiter;
		// exclude ';' so shell-like suffixes such as "demo; rm -rf /" never resolve to "demo".
		switch rest[0] {
		case '<', '>', '/', ' ', '\t', '\r', '\n', ',', ')':
		default:
			return "", false
		}
	}
	if ident == name {
		return "", false
	}
	return ident, true
}

const receivedArgumentsMarker = "\n\nReceived arguments:\n"

// rawArgumentsFromError extracts the raw malformed JSON text recorded by
// ai.ToolCall.SetFinalArguments in ToolCall.ArgumentsError.
func rawArgumentsFromError(errText string) (string, bool) {
	if errText == "" {
		return "", false
	}
	_, raw, ok := strings.Cut(errText, receivedArgumentsMarker)
	if !ok || raw == "" {
		return "", false
	}
	return raw, true
}

func isToolIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isToolIdentChar(b byte) bool {
	return isToolIdentStart(b) || (b >= '0' && b <= '9') || b == '-'
}

// mayNeedPreValidationArrayRepair is a zero-allocation fast-path guard that reports whether
// args might contain a JSON-stringified array for an array-typed schema property.
// Without pre-repair, schema/coerce.go would wrap "[\"a\",\"b\"]" into ["[\"a\",\"b\"]"].
func mayNeedPreValidationArrayRepair(schemaRaw, argsRaw json.RawMessage) bool {
	if len(schemaRaw) == 0 || len(argsRaw) == 0 {
		return false
	}
	if !bytes.Contains(schemaRaw, []byte(`"array"`)) {
		return false
	}
	return hasQuotedBracket(argsRaw)
}

// hasQuotedBracket reports whether raw contains a JSON string whose first non-whitespace
// character is '[' (for example `"[\"a\",\"b\"]"`).
func hasQuotedBracket(raw []byte) bool {
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if !inString {
			if b == '"' {
				inString = true
				// Check whether the string value begins with optional whitespace + '['.
				j := i + 1
				for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\r' || raw[j] == '\n') {
					j++
				}
				if j < len(raw) && raw[j] == '[' {
					return true
				}
			}
			continue
		}
		if escaped {
			escaped = false
			continue
		}
		if b == '\\' {
			escaped = true
			continue
		}
		if b == '"' {
			inString = false
		}
	}
	return false
}

// repairToolArguments runs the full slow-path repair pipeline (outer JSON repair,
// ArgumentPreparer re-run, schema-guided coercion, and strict validation).
// It returns (validatedArgs, true, truncated) only when the repaired arguments pass strict validation.
// truncated is true when outer JSON repair closed unclosed structural delimiters.
func repairToolArguments(toolName string, schemaRaw, rawArgs, preparedArgs json.RawMessage, preparer ArgumentPreparer) (json.RawMessage, bool, bool) {
	candidate := preparedArgs
	if len(candidate) == 0 {
		candidate = rawArgs
	}
	outerChanged := false
	outerTruncated := false
	if !orderedjson.IsObject(candidate) {
		repaired, ok, trunc := repairOuterJSONWithMeta(rawArgs)
		if !ok && !bytes.Equal(candidate, rawArgs) {
			repaired, ok, trunc = repairOuterJSONWithMeta(candidate)
		}
		if !ok {
			return nil, false, false
		}
		candidate = repaired
		outerChanged = true
		outerTruncated = trunc
		if preparer != nil {
			if p, err := preparer.PrepareArguments(candidate); err == nil && len(p) > 0 {
				candidate = p
			}
		}
	}
	repaired, schemaChanged := repairArgsForSchema(schemaRaw, candidate)
	if schemaChanged {
		candidate = repaired
	}
	if !outerChanged && !schemaChanged {
		return nil, false, false
	}
	validated, err := ai.ValidateToolArgumentsJSON(toolName, schemaRaw, candidate)
	if err != nil {
		return nil, false, false
	}
	return validated, true, outerTruncated
}

// repairOuterJSON attempts safe, deterministic repairs on malformed outer JSON object text:
// markdown code fences, XML wrappers, raw control chars / bad backslashes, single-quoted
// keys/values, trailing commas, trailing garbage after the root '}', and unclosed structural
// braces/brackets. Valid JSON objects are returned unchanged with ok=false.
func repairOuterJSON(raw json.RawMessage) (json.RawMessage, bool) {
	repaired, ok, _ := repairOuterJSONWithMeta(raw)
	return repaired, ok
}

// µPi: repairOuterJSONWithMeta performs outer JSON repair and additionally reports
// truncated=true when structural truncation closure (closeUnclosedStructural) fired.
func repairOuterJSONWithMeta(raw json.RawMessage) (json.RawMessage, bool, bool) {
	if orderedjson.IsObject(raw) {
		return raw, false, false
	}
	s := strings.TrimPrefix(string(raw), "\xef\xbb\xbf")
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false, false
	}

	// 1. Strip markdown code fences (```json ... ``` or ``` ... ```).
	if stripped, ok := stripMarkdownFence(s); ok {
		s = stripped
		if b := []byte(s); orderedjson.IsObject(b) {
			return b, true, false
		}
	}

	// 2. Strip a leading XML wrapper tag (e.g. <arguments>{...}</arguments>).
	if strings.HasPrefix(s, "<") {
		if end := strings.IndexByte(s, '>'); end > 0 && end+1 < len(s) {
			after := strings.TrimSpace(s[end+1:])
			if strings.HasPrefix(after, "{") {
				s = after
				if b := []byte(s); orderedjson.IsObject(b) {
					return b, true, false
				}
			}
		}
	}

	// 3. Escape raw control characters and invalid backslashes inside JSON strings.
	if escaped := escapeJSONStrings(s); escaped != s {
		s = escaped
		if b := []byte(s); orderedjson.IsObject(b) {
			return b, true, false
		}
	}

	// 4. Convert single-quoted keys/values to double quotes when present.
	if strings.ContainsRune(s, '\'') {
		if converted := convertSingleQuotesToDouble(s); converted != s {
			s = converted
			if b := []byte(s); orderedjson.IsObject(b) {
				return b, true, false
			}
		}
	}

	// 5. Strip trailing commas before '}' or ']' outside strings.
	if stripped := stripTrailingCommas(s); stripped != s {
		s = stripped
		if b := []byte(s); orderedjson.IsObject(b) {
			return b, true, false
		}
	}

	// 6. Truncate trailing garbage/XML after the matching root closing '}'.
	if truncated, ok := truncateAfterRootDelimiter(s, '{', '}'); ok {
		// Re-run trailing-comma cleanup in case both were present.
		truncated = stripTrailingCommas(truncated)
		if b := []byte(truncated); orderedjson.IsObject(b) {
			return b, true, false
		}
	}

	// 7. Close unclosed structural ']' / '}' when not inside a string literal.
	if closed, ok := closeUnclosedStructural(s); ok {
		closed = stripTrailingCommas(closed)
		if b := []byte(closed); orderedjson.IsObject(b) {
			return b, true, true
		}
	}

	return nil, false, false
}

// stripMarkdownFence unwraps a ```[lang]\n...\n``` fence if s starts with ```.
func stripMarkdownFence(s string) (string, bool) {
	if !strings.HasPrefix(s, "```") {
		return s, false
	}
	rest := s[3:]
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return s, false
	}
	body := rest[nl+1:]
	if closeIdx := strings.LastIndex(body, "```"); closeIdx >= 0 {
		body = body[:closeIdx]
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return s, false
	}
	return body, true
}

// escapeJSONStrings escapes raw control characters (\x00-\x1f) and invalid backslashes
// inside double-quoted JSON strings.
func escapeJSONStrings(data string) string {
	var out strings.Builder
	out.Grow(len(data))
	inString := false
	changed := false

	for i := 0; i < len(data); i++ {
		c := data[i]
		if !inString {
			out.WriteByte(c)
			if c == '"' {
				inString = true
			}
			continue
		}
		switch c {
		case '"':
			out.WriteByte(c)
			inString = false
		case '\\':
			if i+1 >= len(data) {
				out.WriteString(`\\`)
				changed = true
				continue
			}
			next := data[i+1]
			if next == 'u' && i+5 < len(data) && isAllHex(data[i+2:i+6]) {
				out.WriteString(data[i : i+6])
				i += 5
				continue
			}
			if strings.ContainsRune(`"\\/bfnrt`, rune(next)) {
				out.WriteByte(c)
				out.WriteByte(next)
				i++
				continue
			}
			out.WriteString(`\\`)
			changed = true
		case '\b':
			out.WriteString(`\b`)
			changed = true
		case '\f':
			out.WriteString(`\f`)
			changed = true
		case '\n':
			out.WriteString(`\n`)
			changed = true
		case '\r':
			out.WriteString(`\r`)
			changed = true
		case '\t':
			out.WriteString(`\t`)
			changed = true
		default:
			if c < 0x20 {
				_, _ = fmt.Fprintf(&out, `\u%04x`, c)
				changed = true
			} else {
				out.WriteByte(c)
			}
		}
	}
	if !changed {
		return data
	}
	return out.String()
}

func isAllHex(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// convertSingleQuotesToDouble converts single-quoted JSON strings outside double-quoted
// strings into double-quoted strings, preserving apostrophes inside double-quoted strings.
func convertSingleQuotesToDouble(data string) string {
	var out strings.Builder
	out.Grow(len(data))
	inDouble := false
	inSingle := false
	escaped := false
	changed := false

	for i := 0; i < len(data); i++ {
		c := data[i]
		if inDouble {
			out.WriteByte(c)
			if escaped {
				escaped = false
				continue
			}
			switch c {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			}
			continue
		}
		if inSingle {
			if escaped {
				if c == '\'' {
					// Unescape \' inside double-quoted JSON string.
					out.WriteByte('\'')
				} else {
					out.WriteByte('\\')
					out.WriteByte(c)
				}
				escaped = false
				continue
			}
			switch c {
			case '\\':
				escaped = true
			case '\'':
				out.WriteByte('"')
				inSingle = false
			case '"':
				out.WriteString(`\"`)
			default:
				out.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
			out.WriteByte(c)
		case '\'':
			inSingle = true
			changed = true
			out.WriteByte('"')
		default:
			out.WriteByte(c)
		}
	}
	if !changed || inSingle {
		return data
	}
	return out.String()
}

// stripTrailingCommas removes commas immediately preceding '}' or ']' outside JSON strings.
func stripTrailingCommas(data string) string {
	var out strings.Builder
	out.Grow(len(data))
	inString := false
	escaped := false
	changed := false

	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
				continue
			}
			switch c {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(data) && (data[j] == ' ' || data[j] == '\t' || data[j] == '\r' || data[j] == '\n') {
				j++
			}
			if j < len(data) && (data[j] == '}' || data[j] == ']') {
				changed = true
				continue
			}
		}
		out.WriteByte(c)
	}
	if !changed {
		return data
	}
	return out.String()
}

// truncateAfterRootDelimiter finds the matching closeDelim for an opening openDelim at
// index 0 (tracking string/escape state) and strips trailing text after it.
func truncateAfterRootDelimiter(data string, openDelim, closeDelim byte) (string, bool) {
	if len(data) == 0 || data[0] != openDelim {
		return "", false
	}
	depth := 0
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch c {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case openDelim:
			depth++
		case closeDelim:
			depth--
			if depth == 0 {
				if i+1 < len(data) {
					return data[:i+1], true
				}
				return "", false
			}
		}
	}
	return "", false
}

// closeUnclosedStructural appends missing closing ']' and '}' delimiters when the payload
// starts with '{' and ends outside a string literal. It never fabricates string content.
func closeUnclosedStructural(data string) (string, bool) {
	if len(data) == 0 || data[0] != '{' {
		return "", false
	}
	var stack []byte
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch c {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) == 0 || stack[len(stack)-1] != c {
				return "", false
			}
			stack = stack[:len(stack)-1]
		}
	}
	if inString || len(stack) == 0 {
		return "", false
	}
	var out strings.Builder
	out.Grow(len(data) + len(stack))
	out.WriteString(data)
	for i := len(stack) - 1; i >= 0; i-- {
		out.WriteByte(stack[i])
	}
	return out.String(), true
}

// ─── Schema-Guided Argument Coercion ──────────────────────────────────────────

type schemaFieldSpec struct {
	allowsString  bool
	allowsArray   bool
	allowsObject  bool
	allowsNumber  bool
	allowsInteger bool
	allowsBoolean bool
	items         *schemaFieldSpec
	properties    map[string]schemaFieldSpec
}

// repairArgsForSchema performs schema-guided coercions that schema/coerce.go does not cover:
//   - stringified JSON arrays/objects decoded for array/object fields (preserving member order)
//   - chunked string arrays ["a","b"] rejoined into "ab" for string-only fields
//   - whitespace-padded stringified numbers/booleans
//
// It returns (argsRaw, false) when nothing changed.
func repairArgsForSchema(schemaRaw, argsRaw json.RawMessage) (json.RawMessage, bool) {
	if len(schemaRaw) == 0 || len(argsRaw) == 0 || !orderedjson.IsObject(argsRaw) {
		return argsRaw, false
	}
	rootSpec := parseSchemaSpec(schemaRaw)
	if len(rootSpec.properties) == 0 {
		return argsRaw, false
	}
	repaired, changed := repairObjectForSpec(argsRaw, rootSpec)
	if !changed {
		return argsRaw, false
	}
	return repaired, true
}

func parseSchemaSpec(schemaRaw json.RawMessage) schemaFieldSpec {
	var raw map[string]any
	if err := json.Unmarshal(schemaRaw, &raw); err != nil || raw == nil {
		return schemaFieldSpec{}
	}
	defs := collectSchemaDefs(raw)
	return extractFieldSpec(raw, defs, 0)
}

func collectSchemaDefs(root map[string]any) map[string]map[string]any {
	defs := map[string]map[string]any{}
	for _, key := range []string{"$defs", "definitions"} {
		m, ok := root[key].(map[string]any)
		if !ok {
			continue
		}
		for name, val := range m {
			if sub, ok := val.(map[string]any); ok {
				defs["#/"+key+"/"+name] = sub
			}
		}
	}
	return defs
}

func extractFieldSpec(node map[string]any, defs map[string]map[string]any, depth int) schemaFieldSpec {
	if node == nil || depth > 8 {
		return schemaFieldSpec{}
	}
	if ref, ok := node["$ref"].(string); ok {
		if target, found := defs[ref]; found {
			return extractFieldSpec(target, defs, depth+1)
		}
	}
	var spec schemaFieldSpec
	switch t := node["type"].(type) {
	case string:
		spec.addType(t)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok {
				spec.addType(s)
			}
		}
	}
	for _, unionKey := range []string{"anyOf", "oneOf"} {
		if list, ok := node[unionKey].([]any); ok {
			for _, branch := range list {
				if sub, ok := branch.(map[string]any); ok {
					spec.merge(extractFieldSpec(sub, defs, depth+1))
				}
			}
		}
	}
	if props, ok := node["properties"].(map[string]any); ok {
		spec.allowsObject = true
		if spec.properties == nil {
			spec.properties = make(map[string]schemaFieldSpec, len(props))
		}
		for name, val := range props {
			if sub, ok := val.(map[string]any); ok {
				spec.properties[name] = extractFieldSpec(sub, defs, depth+1)
			}
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		spec.allowsArray = true
		itemSpec := extractFieldSpec(items, defs, depth+1)
		spec.items = &itemSpec
	}
	return spec
}

func (s *schemaFieldSpec) addType(t string) {
	switch t {
	case "string":
		s.allowsString = true
	case "array":
		s.allowsArray = true
	case "object":
		s.allowsObject = true
	case "number":
		s.allowsNumber = true
	case "integer":
		s.allowsInteger = true
	case "boolean":
		s.allowsBoolean = true
	}
}

func (s *schemaFieldSpec) merge(other schemaFieldSpec) {
	s.allowsString = s.allowsString || other.allowsString
	s.allowsArray = s.allowsArray || other.allowsArray
	s.allowsObject = s.allowsObject || other.allowsObject
	s.allowsNumber = s.allowsNumber || other.allowsNumber
	s.allowsInteger = s.allowsInteger || other.allowsInteger
	s.allowsBoolean = s.allowsBoolean || other.allowsBoolean
	if s.items == nil && other.items != nil {
		s.items = other.items
	}
	if len(other.properties) > 0 {
		if s.properties == nil {
			s.properties = make(map[string]schemaFieldSpec, len(other.properties))
		}
		for k, v := range other.properties {
			if _, exists := s.properties[k]; !exists {
				s.properties[k] = v
			}
		}
	}
}

func repairObjectForSpec(raw json.RawMessage, spec schemaFieldSpec) (json.RawMessage, bool) {
	obj, err := orderedjson.Parse(raw)
	if err != nil {
		return raw, false
	}
	changed := false
	for _, key := range obj.Keys() {
		fieldSpec, ok := spec.properties[key]
		if !ok {
			continue
		}
		val, _ := obj.Get(key)
		repairedVal, fieldChanged := repairValueForSpec(val, fieldSpec)
		if fieldChanged {
			obj.Set(key, repairedVal)
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	out, err := obj.MarshalJSON()
	if err != nil {
		return raw, false
	}
	return out, true
}

func repairValueForSpec(raw json.RawMessage, spec schemaFieldSpec) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw, false
	}
	switch trimmed[0] {
	case '"':
		return repairStringValueForSpec(trimmed, spec)
	case '[':
		return repairArrayValueForSpec(trimmed, spec)
	case '{':
		if spec.allowsObject && len(spec.properties) > 0 {
			return repairObjectForSpec(trimmed, spec)
		}
		return raw, false
	default:
		return raw, false
	}
}

func repairStringValueForSpec(raw json.RawMessage, spec schemaFieldSpec) (json.RawMessage, bool) {
	var str string
	if err := json.Unmarshal(raw, &str); err != nil {
		return raw, false
	}
	inner := strings.TrimSpace(str)
	if inner == "" {
		return raw, false
	}
	// Stringified JSON array for an array-typed (non-string) property.
	if spec.allowsArray && !spec.allowsString && strings.HasPrefix(inner, "[") {
		if decoded, ok := parseEmbeddedJSONContainer(inner, '[', ']'); ok {
			if spec.items != nil {
				if repairedArr, arrChanged := repairArrayElements(decoded, *spec.items); arrChanged {
					return repairedArr, true
				}
			}
			return decoded, true
		}
	}
	// Stringified JSON object for an object-typed (non-string) property.
	if spec.allowsObject && !spec.allowsString && strings.HasPrefix(inner, "{") {
		if decoded, ok := parseEmbeddedJSONContainer(inner, '{', '}'); ok {
			if len(spec.properties) > 0 {
				if repairedObj, objChanged := repairObjectForSpec(decoded, spec); objChanged {
					return repairedObj, true
				}
			}
			return decoded, true
		}
	}
	// Whitespace-padded or case-varied stringified boolean for boolean-only property.
	if spec.allowsBoolean && !spec.allowsString {
		switch strings.ToLower(inner) {
		case "true":
			if str != "true" {
				return json.RawMessage("true"), true
			}
		case "false":
			if str != "false" {
				return json.RawMessage("false"), true
			}
		}
	}
	// µPi: Whitespace-padded stringified number for number/integer-only property.
	// Integer-only schemas require an exact integer via ParseInt so " 42.5 " is not
	// silently truncated to 42 by downstream schema coercion.
	if (spec.allowsNumber || spec.allowsInteger) && !spec.allowsString && inner != str {
		if spec.allowsInteger && !spec.allowsNumber {
			if _, err := strconv.ParseInt(inner, 10, 64); err == nil && json.Valid([]byte(inner)) {
				return json.RawMessage(inner), true
			}
		} else if f, err := strconv.ParseFloat(inner, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			if json.Valid([]byte(inner)) {
				return json.RawMessage(inner), true
			}
		}
	}
	return raw, false
}

func repairArrayValueForSpec(raw json.RawMessage, spec schemaFieldSpec) (json.RawMessage, bool) {
	// Chunked string-array rejoining: ["part1", "part2"] -> "part1part2"
	// ONLY when schema expects string and does NOT allow array or object, and EVERY element is a string.
	if spec.allowsString && !spec.allowsArray && !spec.allowsObject {
		var elems []json.RawMessage
		if err := json.Unmarshal(raw, &elems); err != nil || len(elems) == 0 {
			return raw, false
		}
		var sb strings.Builder
		for _, elem := range elems {
			et := bytes.TrimSpace(elem)
			if len(et) == 0 || et[0] != '"' {
				return raw, false
			}
			var s string
			if err := json.Unmarshal(et, &s); err != nil {
				return raw, false
			}
			sb.WriteString(s)
		}
		encoded, err := json.Marshal(sb.String())
		if err != nil {
			return raw, false
		}
		return encoded, true
	}
	if spec.allowsArray && spec.items != nil {
		return repairArrayElements(raw, *spec.items)
	}
	return raw, false
}

func repairArrayElements(raw json.RawMessage, itemSpec schemaFieldSpec) (json.RawMessage, bool) {
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil {
		return raw, false
	}
	changed := false
	for i, elem := range elems {
		repaired, elemChanged := repairValueForSpec(elem, itemSpec)
		if elemChanged {
			elems[i] = repaired
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(elems)
	if err != nil {
		return raw, false
	}
	return out, true
}

// parseEmbeddedJSONContainer validates a stringified JSON array or object, applying safe
// repair (trailing commas, trailing XML/text garbage after the matching delimiter, single quotes).
func parseEmbeddedJSONContainer(s string, openDelim, closeDelim byte) (json.RawMessage, bool) {
	if b := []byte(s); json.Valid(b) && len(b) > 0 && b[0] == openDelim {
		return b, true
	}
	cand := escapeJSONStrings(s)
	if strings.ContainsRune(cand, '\'') {
		cand = convertSingleQuotesToDouble(cand)
	}
	cand = stripTrailingCommas(cand)
	if b := []byte(cand); json.Valid(b) && len(b) > 0 && b[0] == openDelim {
		return b, true
	}
	if truncated, ok := truncateAfterRootDelimiter(cand, openDelim, closeDelim); ok {
		truncated = stripTrailingCommas(truncated)
		if b := []byte(truncated); json.Valid(b) && len(b) > 0 && b[0] == openDelim {
			return b, true
		}
	}
	return nil, false
}
