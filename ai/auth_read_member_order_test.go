package ai

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// readMemberOrderCase is an auth.json whose credential members are not in the codec's struct order. Pi's read() returns the JSON.parse'd object, so a read
// credential serializes with the file's member order (packages/coding-agent/src/core/auth-storage.ts:443-448 AuthStorage.read, :498-507 readStoredCredential,
// :282-285 ReadOnlyAuthStorage.read at f6600b58f347). Provider-owned members the typed form does not model keep their place.
type readMemberOrderCase struct {
	Name     string `json:"name"`
	File     string `json:"file"`
	Provider string `json:"provider"`
	// Want is the entry as JSON.stringify writes the credential read from the file.
	Want string `json:"-"`
	// WritableWant is the writable store's result when it differs: it resolves a command key, as Pi's AuthStorage.read does.
	WritableWant string `json:"-"`
}

var readMemberOrderCases = []readMemberOrderCase{
	{Name: "oauth with access first (parity scenario oauth/24)", File: `{"p":{"type":"oauth","access":"a","refresh":"r","expires":123}}`, Provider: "p",
		Want: `{"type":"oauth","access":"a","refresh":"r","expires":123}`},
	{Name: "oauth with an unmodelled member between modelled ones", File: `{"p":{"access":"a","custom":{"z":1,"a":2},"type":"oauth","expires":5,"refresh":"r","projectId":"x"}}`, Provider: "p",
		Want: `{"access":"a","custom":{"z":1,"a":2},"type":"oauth","expires":5,"refresh":"r","projectId":"x"}`},
	{Name: "oauth with the unmodelled member last", File: `{"p":{"expires":5,"refresh":"r","access":"a","type":"oauth","zzz":true}}`, Provider: "p",
		Want: `{"expires":5,"refresh":"r","access":"a","type":"oauth","zzz":true}`},
	{Name: "api key with env members in file order", File: `{"p":{"env":{"B":"2","A":"1"},"key":"k","type":"api_key"}}`, Provider: "p",
		Want: `{"env":{"B":"2","A":"1"},"key":"k","type":"api_key"}`},
	{Name: "api key reference resolves in place", File: `{"p":{"key":"$ORDER_KEY","extra":1,"type":"api_key","env":{"ORDER_KEY":"v"}}}`, Provider: "p",
		Want: `{"key":"v","extra":1,"type":"api_key","env":{"ORDER_KEY":"v"}}`},
	{Name: "api key command is not resolved", File: `{"p":{"key":"!echo x","type":"api_key","note":"n"}}`, Provider: "p",
		Want: `{"key":"!echo x","type":"api_key","note":"n"}`, WritableWant: `{"key":"x","type":"api_key","note":"n"}`},
	{Name: "integer-like members come first", File: `{"p":{"type":"api_key","key":"k","b":1,"2":"x","1":"y"}}`, Provider: "p",
		Want: `{"1":"y","2":"x","type":"api_key","key":"k","b":1}`},
	{Name: "catalog members keep their place", File: `{"p":{"availableModelIds":["m"],"type":"oauth","scope":"s","gatewayConfig":{"a":1},"access":"a","refresh":"r","expires":7}}`, Provider: "p",
		Want: `{"availableModelIds":["m"],"type":"oauth","scope":"s","gatewayConfig":{"a":1},"access":"a","refresh":"r","expires":7}`},
}

func (c readMemberOrderCase) writableWant() string {
	if c.WritableWant != "" {
		return c.WritableWant
	}
	return c.Want
}

func writeReadMemberOrderFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent", "auth.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// readMemberOrderGo reads each case through the read-only and the writable store and returns the serialized credentials.
func readMemberOrderGo(t *testing.T, c readMemberOrderCase) (readOnly, writable string) {
	t.Helper()
	t.Setenv("ORDER_KEY", "env-value")
	path := writeReadMemberOrderFile(t, c.File)
	ctx := context.Background()
	serialize := func(store CredentialStore) string {
		credential, err := store.Read(ctx, c.Provider)
		if err != nil || credential == nil {
			t.Fatalf("%s: read = %v, %v", c.Name, credential, err)
		}
		data, err := json.Marshal(credential)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	auth, err := NewAuthStorage(path)
	if err != nil {
		t.Fatal(err)
	}
	return serialize(NewReadOnlyAuthStorage(path)), serialize(auth)
}

// TestReadCredentialKeepsFileMemberOrder checks both stores against the literal JSON of the file member order.
func TestReadCredentialKeepsFileMemberOrder(t *testing.T) {
	for _, c := range readMemberOrderCases {
		t.Run(c.Name, func(t *testing.T) {
			readOnly, writable := readMemberOrderGo(t, c)
			if readOnly != c.Want {
				t.Errorf("read-only store\n got  %s\n want %s", readOnly, c.Want)
			}
			if writable != c.writableWant() {
				t.Errorf("writable store\n got  %s\n want %s", writable, c.writableWant())
			}
		})
	}
}
