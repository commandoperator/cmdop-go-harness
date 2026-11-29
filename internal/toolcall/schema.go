package toolcall

import (
	"errors"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const toolSchemaURL = "https://example.invalid/tool-schema.json"

// Only the caller's supplied schema and bundled standard metaschemas may be
// resolved. Never resolve a schema through the filesystem or network.
type localSchemaLoader struct{}

func (localSchemaLoader) Load(string) (any, error) {
	return nil, errors.New("external schema resources disabled")
}

func compileToolSchema(raw string) (*jsonschema.Schema, error) {
	if !boundedToolJSON(raw) {
		return nil, errors.New("agent: invalid or excessive tool input schema")
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return nil, errors.New("agent: invalid tool input schema")
	}
	obj, ok := doc.(map[string]any)
	if !ok || obj["type"] != "object" {
		return nil, errors.New("agent: tool input schema must declare an object")
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(localSchemaLoader{})
	if err := c.AddResource(toolSchemaURL, doc); err != nil {
		return nil, errors.New("agent: invalid tool input schema resource")
	}
	schema, err := c.Compile(toolSchemaURL)
	if err != nil {
		return nil, errors.New("agent: invalid or unsupported tool input schema")
	}
	return schema, nil
}

func validateToolArguments(schema *jsonschema.Schema, raw string) bool {
	// Preserve exact JSON numbers for schema constraints. Typed decoding is
	// separate and may impose stricter Go representation requirements.
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	return err == nil && schema.Validate(value) == nil
}
