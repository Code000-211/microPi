package sdk

import (
	"bytes"
	"reflect"
	"testing"
)

// TestTypeOmitsTheCodecFamily is the evidence of divergence D198: the Codec family of Pi's Type is not served, so none of its members exists.
func TestTypeOmitsTheCodecFamily(t *testing.T) {
	methods := reflect.TypeOf(Type)
	for _, name := range []string{"Codec", "Decode", "Encode", "DecodeBuilder", "EncodeBuilder", "IsCodec"} {
		if _, exists := methods.MethodByName(name); exists {
			t.Errorf("Type.%s exists; D198 records that the Codec family is not served", name)
		}
	}
}

// TestTypeSchemaRootKeepsItsDeclaredOrderOnTheWire: a tool registered with TSchema.Schema() writes the root in the order Type wrote it, without the member that records it, where a plain
// map writes its keys alphabetically.
func TestTypeSchemaRootKeepsItsDeclaredOrderOnTheWire(t *testing.T) {
	schema := Type.Object(NewOrderedObject("b", Type.String(), "a", Type.Optional(Type.Number())), NewOrderedObject("description", "d", "additionalProperties", false))
	want, err := schema.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := schemaRoot(schema.Schema()).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("root written as %s, want %s", got, want)
	}
	plain, err := schemaRoot(Schema{"type": "object", "properties": map[string]any{}}).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != `{"properties":{},"type":"object"}` {
		t.Errorf("a plain map is written as %s", plain)
	}
}
