package app

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/chord/delta"
	"github.com/MichaelKinsy/PiG/chord/next/contracts"
	"github.com/MichaelKinsy/PiG/chord/next/host"
	"github.com/MichaelKinsy/PiG/chord/next/store"
	"github.com/MichaelKinsy/PiG/chord/nextnode/plugins"
)

// D462: an archive PiG made round-trips through PiG with every row the stores hold. PiG's worker has two stores (the plugins'
// `store.sqlite` and the kit's `kit.sqlite`) and its server has two hosts; the archive has one `store.archive` and one
// `server.archive`, as Pi's has.

// piGProject is a started app with project p1 holding plugin data (a persisted document, table rows, a file with versions in the kit's
// Files index) and the server's records of p1 (the meta plugin's document and two table rows), and the archive an export of p1 made
// with p1's worker stopped. goRow also gives the Go host a row of p1 (an owner Pi's one host knows nothing of).
func piGProject(t *testing.T, goRow bool) (s started, meta *plugins.NodeReference, archive string) {
	t.Helper()
	s = startTestApp(t, map[string]map[string]string{"notes": notesPlugin, "meta": metaPlugin}, projectOptions(t))
	meta, err := s.app.Node.Get(background, metaStore, delta.NewJsonObject(0), host.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(meta.Release)
	metaSet(t, meta, "p1", "first", "red")
	metaSet(t, meta, "p1", "first", "blue")
	address := projectAddress("p1")
	p1 := holdNotes(t, s, "p1")
	write(t, p1, "buy milk")
	for _, call := range [][2]string{{"visit", "home"}, {"visit", "home"}, {"visit", "about"}, {"attach", "report text"}, {"attach", "report text, again"}} {
		if _, err := p1.Call(call[0], call[1], background); err != nil {
			t.Fatal(err)
		}
	}
	p1.Release()
	if err := s.app.Workers["project"].Stop(address, background); err != nil {
		t.Fatal(err)
	}
	if goRow {
		goHostHolds(t, s, address)
	}
	archive = filepath.Join(t.TempDir(), "p1.tar")
	if err := s.app.ExportData(address, archive, background); err != nil {
		t.Fatal(err)
	}
	return s, meta, archive
}

// piTable is one table of a store's export: how many rows it holds and how it is defined.
type piTable struct {
	Puts        int64               `json:"puts"`
	Version     int                 `json:"version"`
	Fingerprint string              `json:"fingerprint"`
	Key         []string            `json:"key"`
	Indexes     map[string][]string `json:"indexes"`
}

// piDescription is what an export of a store holds: per table its rows, the documents' records and revisions, the archive's own count
// of its writes.
type piDescription struct {
	Tables    map[string]piTable `json:"tables"`
	Documents struct {
		Creates   int64 `json:"creates"`
		Revisions int64 `json:"revisions"`
	} `json:"documents"`
	Writes int64 `json:"writes"`
	Files  struct {
		Report      []string          `json:"report"`
		Texts       map[string]string `json:"texts"`
		UploadsDocs int               `json:"uploadsDocs"`
		Summary     struct {
			Files    float64 `json:"files"`
			Versions float64 `json:"versions"`
		} `json:"summary"`
	} `json:"files"`
	StagingEntries []string `json:"stagingEntries"`
	Error          string   `json:"error"`
}

// describeStore is what the export of the store file at path holds (nothing for a file that is not there).
func describeStore(t *testing.T, path string) piDescription {
	t.Helper()
	described := piDescription{Tables: map[string]piTable{}}
	if !Exists(path) {
		return described
	}
	opened := openStoreAt(t, path)
	defer func() {
		if err := opened.Close(background); err != nil {
			t.Fatal(err)
		}
	}()
	exported, err := opened.Export(background)
	if err != nil {
		t.Fatal(err)
	}
	return describeParts(t, exported)
}

// describeParts is what the stream of archive parts holds; it closes the stream.
func describeParts(t *testing.T, parts store.PartIterator) piDescription {
	t.Helper()
	described := piDescription{Tables: map[string]piTable{}}
	defer func() { _ = parts.Close() }()
	for {
		part, ok, err := parts.Next(background)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return described
		}
		switch part := part.(type) {
		case *store.TableDefinitionWrite:
			described.Tables[part.Table] = piTable{Version: part.Version, Fingerprint: part.Fingerprint, Key: part.Key, Indexes: map[string][]string{}}
		case *store.IndexWrite:
			described.Tables[part.Table].Indexes[part.Name] = part.Columns
		case *store.PutWrite:
			table := described.Tables[part.Table]
			table.Puts++
			described.Tables[part.Table] = table
		case *store.DocumentCreate:
			described.Documents.Creates++
		case *store.DocumentRevisionWrite:
			described.Documents.Revisions++
		case *store.EndPart:
			described.Writes = part.Writes
		}
	}
}

// dumpHost is everything the host directory dir's two stores hold, as text per table (its definition, indexes and rows) and per document
// (its address and its revisions' contents), the allocator's ids and the seqs left out: what an import into another store must keep.
func dumpHost(t *testing.T, dir string) map[string]string {
	dump := map[string]string{}
	rows := map[string][]string{}
	for _, name := range []string{archiveStore, kitStore} {
		path := filepath.Join(dir, name)
		if !Exists(path) {
			continue
		}
		opened := openStoreAt(t, path)
		exported, err := opened.Export(background)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[int64]string{}
		for {
			part, ok, err := exported.Next(background)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				break
			}
			switch part := part.(type) {
			case *store.TableDefinitionWrite:
				rows["table "+part.Table] = append(rows["table "+part.Table], jsonOf(t, part))
			case *store.IndexWrite:
				rows["table "+part.Table] = append(rows["table "+part.Table], jsonOf(t, part))
			case *store.PutWrite:
				rows["table "+part.Table] = append(rows["table "+part.Table], jsonOf(t, part))
			case *store.DocumentCreate:
				key := ""
				if part.Record.Key != nil {
					key = *part.Record.Key
				}
				ids[part.Record.ID] = "document " + part.Record.Owner + "|" + part.Record.Namespace + "|" + part.Record.Kind + "|" + key + "|" + string(part.Record.History)
				rows[ids[part.Record.ID]] = append(rows[ids[part.Record.ID]], "")
			case *store.DocumentRevisionWrite:
				rows[ids[part.ID]] = append(rows[ids[part.ID]], jsonOf(t, part.Content))
			}
		}
		if err := errors.Join(exported.Close(), opened.Close(background)); err != nil {
			t.Fatal(err)
		}
	}
	for name, lines := range rows {
		if strings.HasPrefix(name, "table ") {
			slices.Sort(lines)
		}
		dump[name] = strings.Join(lines, "\n")
	}
	return dump
}

func sameDump(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for name, text := range want {
		have, ok := got[name]
		if !ok {
			t.Errorf("%s: %s is missing", what, name)
		} else if have != text {
			t.Errorf("%s: %s differs:\n got %s\nwant %s", what, name, have, text)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s: %s is not in the original", what, name)
		}
	}
	if len(want) == 0 {
		t.Errorf("%s: the original holds nothing", what)
	}
}

// servingHost is the app's Go host serving more owners (Serves is what routes an archive's server part): the Go host row of goHostHolds
// is an owner of the Go host, as an embedder's host-keyed facet would be.
type servingHost struct {
	host.Host
	owners []string
}

func (h *servingHost) Serves(name string) bool {
	return slices.Contains(h.owners, name) || h.Host.Serves(name)
}

// PiG -> PiG: an archive PiG made, imported by PiG as another address, leaves the worker's two stores and the server's records and rows
// of the copy as the original's, table by table and document by document (everything but the allocator's ids and the seqs).
func TestAPiGArchiveRoundTripsThroughPiGWithEverythingTheStoresHold(t *testing.T) {
	s, meta, archive := piGProject(t, true)
	s.app.Host = &servingHost{Host: s.app.Host, owners: []string{"test.go"}}
	if err := s.app.ImportData(archive, projectAddress("p2"), background); err != nil {
		t.Fatal(err)
	}
	original := dumpHost(t, WorkerDirectory(s.dataDir, projectAddress("p1")))
	sameDump(t, "the copy's stores", dumpHost(t, WorkerDirectory(s.dataDir, projectAddress("p2"))), original)
	for _, table := range []string{"table chord.app.files:files", "table test.store:test.visits"} {
		if !strings.Contains(original[table], `"put"`) {
			t.Errorf("the original holds no rows of %s: the comparison proves nothing", table)
		}
	}
	if title, labels := metaGet(t, meta, "p2"); title != "first" || !slices.Equal(slices.Sorted(slices.Values(labels)), []string{"blue", "red"}) {
		t.Errorf("p2's meta = %q %v, want p1's", title, labels)
	}
	goRows := func(address contracts.Address) int64 {
		exported, err := s.app.Host.ExportHostData(address, background)
		if err != nil {
			t.Fatal(err)
		}
		return describeParts(t, exported).Tables["test.go:rows"].Puts
	}
	if got, want := goRows(projectAddress("p2")), goRows(projectAddress("p1")); got != want || want != 1 {
		t.Errorf("the Go host holds %d rows of p2, %d of p1, want 1 of each", got, want)
	}
}
