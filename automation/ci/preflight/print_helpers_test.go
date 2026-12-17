// SPDX-License-Identifier: MIT

package main

import (
	"slices"
	"strings"
)

// logLines splits the way the runner does: a carriage return ends a line as a newline does.
func logLines(log string) []string {
	return strings.FieldsFunc(log, func(r rune) bool { return r == '\n' || r == '\r' })
}

// workflowCommands are the lines of the log the runner would run as a workflow command: "::command" and the legacy
// "##[command]", at the start of the line or after spaces and tabs.
func workflowCommands(log string) []string {
	var out []string
	for _, l := range logLines(log) {
		if at := strings.TrimLeft(l, " \t"); strings.HasPrefix(at, "::") || strings.HasPrefix(at, "##[") {
			out = append(out, l)
		}
	}
	return out
}

type hostileText struct{ name, text string }

// hostileTexts are what a pull request can put into a printed text: line breaks of every kind, GitHub's escapes as
// literal text, and a workflow command at the start and in the middle.
var hostileTexts = append(slices.Clone(plainHostileTexts), legacyHostileTexts()...)

var plainHostileTexts = []hostileText{
	{"a newline and a command", "ok\n::error file=x::injected"},
	{"a carriage return and a mask", "ok\r::add-mask::x"},
	{"a CRLF and a mask", "ok\r\n::add-mask::x"},
	{"a command at the start", "::error::first"},
	{"a command in the middle", "a ::error::mid b"},
	{"a percent sign", "100% of %"},
	{"the escape of a newline as text", "%0A::warning::y"},
	{"the escape of a carriage return as text", "%0D::warning::y"},
	{"the escape of a percent sign as text", "%25 %250A"},
	{"a unicode line separator", "a\u2028::error::z"},
}

// legacyHostileTexts are the legacy workflow commands in every place a pull request can put them.
func legacyHostileTexts() []hostileText {
	var out []hostileText
	for _, c := range []string{"##[error]x", "##[set-output name=a;]b", "##[add-mask]s"} {
		for _, p := range []struct{ name, text string }{
			{"alone", c},
			{"after a newline", "ok\n" + c},
			{"after a CRLF", "ok\r\n" + c},
			{"after spaces", "ok\n  \t " + c},
			{"in the middle", "a " + c + " b"},
		} {
			out = append(out, hostileText{"legacy " + c + " " + p.name, p.text})
		}
	}
	return out
}

// legacyLeft says whether the log holds the sequence that opens a legacy workflow command anywhere. The tool prints
// no such sequence of its own, so one in the log came from a pull request and was not made inert.
func legacyLeft(log string) bool { return strings.Contains(log, "##[") }

// outsideCodeSpans is s without its Markdown code spans: a run of n backticks up to the next run of exactly n.
func outsideCodeSpans(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '`' {
			out.WriteByte(s[i])
			i++
			continue
		}
		n := 0
		for i+n < len(s) && s[i+n] == '`' {
			n++
		}
		end := -1
		for j := i + n; j < len(s); {
			if s[j] != '`' {
				j++
				continue
			}
			m := 0
			for j+m < len(s) && s[j+m] == '`' {
				m++
			}
			if m == n {
				end = j + m
				break
			}
			j += m
		}
		if end < 0 {
			out.WriteString(s[i : i+n])
			i += n
			continue
		}
		i = end
	}
	return out.String()
}
