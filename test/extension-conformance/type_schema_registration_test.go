package extensionconformance

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// typeSchemaToolParameters is the schema the SDK fixtures build for their "type-schema-tool" ("conformance tool parameters" in
// testdata/type-tool-parameters.json). The in-process Go reference registers a tool of that name with it, so every transport
// lists the same tools (TestConformance_TransportsMatch); the SDK cells register the same tool built with their own Type.
func typeSchemaToolParameters() json.RawMessage {
	return typeVectorParameters("conformance tool parameters")
}

// typeEngineToolParameters is the schema the SDK fixtures build for the parameters of the tool "type-engine-tool"
// ("conformance engine tool parameters"): one property per member of Type that the host's type engine serves.
func typeEngineToolParameters() json.RawMessage {
	return typeVectorParameters("conformance engine tool parameters")
}

func typeVectorParameters(caseName string) json.RawMessage {
	raw, err := os.ReadFile(filepath.Join("testdata", "type-tool-parameters.json"))
	if err != nil {
		panic(err)
	}
	var file struct {
		Cases []struct {
			Name   string
			Result json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		panic(err)
	}
	for _, c := range file.Cases {
		if c.Name == caseName {
			var result struct{ JSON string }
			if err := json.Unmarshal(c.Result, &result); err != nil {
				panic(err)
			}
			return json.RawMessage(result.JSON)
		}
	}
	panic("the case \"" + caseName + "\" is missing")
}
