package codingagent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/sessionentry"
)

// pi: session-manager.ts migrateToCurrentVersion finds the header with `entries.find((e) => e.type === "session")`, which reads undefined for a
// record that is not an object, so one ahead of the header is passed over.
func TestMigrateSessionEntriesPassesOverRecordsThatAreNotObjectsWhenFindingTheHeader(t *testing.T) {
	header := `{"type":"session","version":2,"id":"abc","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/w"}`
	message := `{"type":"message","id":"a1","parentId":null,"timestamp":"t","message":{"role":"hookMessage","content":"x","timestamp":1}}`
	for _, bad := range []string{"42", `"s"`, "true", "[1]"} {
		entries := []FileEntry{sessionentry.DecodeFileEntry([]byte(bad)), sessionentry.DecodeFileEntry([]byte(header)), sessionentry.DecodeFileEntry([]byte(message))}
		if err := MigrateSessionEntries(entries); err != nil {
			t.Fatalf("%s before the header: %v", bad, err)
		}
		if got := string(entries[0].Raw()); got != bad {
			t.Errorf("%s was rewritten to %s", bad, got)
		}
		if got := string(entries[1].Raw()); !strings.Contains(got, `"version":3`) {
			t.Errorf("%s before the header: the header was not migrated: %s", bad, got)
		}
		if got := string(entries[2].Raw()); !strings.Contains(got, `"role":"custom"`) {
			t.Errorf("%s before the header: the version 2 migration did not run: %s", bad, got)
		}
	}
}

// session-manager.ts migrateV1ToV2 runs `entry.id = generateId(ids); entry.parentId = prevId; prevId = entry.id` on every record after the header. On an array that
// write is an unserialized property, so the record stays as it was and the chain still goes through it: the record after it is parented to the array's id, not to
// the record before it. On a number, string or boolean the write throws a TypeError in strict mode ("Cannot create property 'id' on <type> '<value>'").
func TestMigrateV1ToV2ChainsThroughAnArrayRecordAndRefusesAPrimitiveAsPiDoes(t *testing.T) {
	header := `{"type":"session","version":1,"id":"abc","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/w"}`
	message := `{"type":"message","timestamp":"t","message":{"role":"user","content":"x","timestamp":1}}`
	entries := []FileEntry{sessionentry.DecodeFileEntry([]byte(header)), sessionentry.DecodeFileEntry([]byte(message)), sessionentry.DecodeFileEntry([]byte("[1,2]")), sessionentry.DecodeFileEntry([]byte(message))}
	if err := MigrateSessionEntries(entries); err != nil {
		t.Fatal(err)
	}
	if got := string(entries[2].Raw()); got != "[1,2]" {
		t.Fatalf("the array record was rewritten to %s", got)
	}
	var first, last struct {
		ID       string  `json:"id"`
		ParentID *string `json:"parentId"`
	}
	if err := json.Unmarshal(entries[1].Raw(), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(entries[3].Raw(), &last); err != nil {
		t.Fatal(err)
	}
	if last.ParentID == nil || *last.ParentID == "" || *last.ParentID == first.ID {
		t.Fatalf("the record after the array has parentId %v: want the id the array took, which is neither the first record's %q nor empty", last.ParentID, first.ID)
	}
	for _, c := range []struct{ line, want string }{
		{"42", "Cannot create property 'id' on number '42'"}, {`"s"`, "Cannot create property 'id' on string 's'"}, {"true", "Cannot create property 'id' on boolean 'true'"},
	} {
		err := MigrateSessionEntries([]FileEntry{sessionentry.DecodeFileEntry([]byte(header)), sessionentry.DecodeFileEntry([]byte(c.line))})
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: error %v, want %q", c.line, err, c.want)
		}
	}
}
