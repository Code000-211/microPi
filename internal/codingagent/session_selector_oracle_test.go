package codingagent

// Shared fixtures and helpers of the session selector tests. The Pi oracle comparison tests that used them were removed with the rest
// of the oracle apparatus; the fixtures and helpers the remaining tests use stay.

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/MichaelKinsy/PiG/internal/jsstring"
)

type sessionOracleInfo struct {
	Path              string `json:"path"`
	ID                string `json:"id"`
	CWD               string `json:"cwd"`
	Name              string `json:"name,omitempty"`
	ParentSessionPath string `json:"parentSessionPath,omitempty"`
	Modified          string `json:"modified"`
	MessageCount      int    `json:"messageCount"`
	FirstMessage      string `json:"firstMessage"`
	AllMessagesText   string `json:"allMessagesText"`
}

func sessionOracleFixtures() (small, big, all []sessionOracleInfo) {
	mk := func(i int, name, parent string) sessionOracleInfo {
		return sessionOracleInfo{
			Path: fmt.Sprintf("/work/sessions/s%02d.jsonl", i), ID: fmt.Sprintf("id%02d", i), CWD: "/work/proj",
			Name: name, ParentSessionPath: parent, Modified: time.Date(2018, 2, 1, 12, i, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z"),
			MessageCount: i + 1, FirstMessage: fmt.Sprintf("message number %d about topic%d", i, i%3), AllMessagesText: fmt.Sprintf("message number %d about topic%d deploy", i, i%3),
		}
	}
	for i := range 3 {
		small = append(small, mk(i, []string{"", "named", ""}[i], ""))
	}
	for i := range 14 {
		name, parent := "", ""
		if i%4 == 1 {
			name = fmt.Sprintf("named-%d", i)
			// A name padded with characters only one of Go's and JavaScript's trim removes: U+FEFF and U+0085.
			switch i {
			case 5:
				name = "\ufeff\u00a0spaced\u0085"
			case 9:
				name = "\u0085tab\there\ufeff"
			}
		}
		if i%3 == 2 {
			parent = fmt.Sprintf("/work/sessions/s%02d.jsonl", i-1)
		}
		big = append(big, mk(i, name, parent))
	}
	all = append(append([]sessionOracleInfo{}, big...), mk(20, "elsewhere", ""), mk(21, "", ""))
	all[len(all)-1].CWD = "/other/place"
	return small, big, all
}

// piJSONLines reads rows through JSON as the oracle's output was read: a lone surrogate, which a cursor can leave in a row when it sits inside an astral character, becomes U+FFFD.
func piJSONLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = asPiJSON(line)
	}
	return out
}

// asPiJSON is the text as the oracle's JSON delivers Pi's strings: a lone surrogate, which Pig keeps as WTF-8, reads back as U+FFFD.
func asPiJSON(text string) string {
	encoded, err := jsstring.MarshalJSON(text)
	if err != nil {
		return text
	}
	var decoded string
	if json.Unmarshal(encoded, &decoded) != nil {
		return text
	}
	return decoded
}
