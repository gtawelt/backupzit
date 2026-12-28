package server_test

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

type openAPIDoc struct {
	Paths      map[string]map[string]openAPIOperation `json:"paths"`
	Components struct {
		Schemas    map[string]any              `json:"schemas"`
		Responses  map[string]openAPIResponse  `json:"responses"`
		Parameters map[string]openAPIParameter `json:"parameters"`
	} `json:"components"`
}

type openAPIParameter struct {
	In, Name string
	Schema   map[string]any
	Ref      string `json:"$ref"`
}

type openAPIOperation struct {
	OperationID string
	Description string
	Parameters  []openAPIParameter
	Responses   map[string]openAPIResponse
	Security    []map[string][]string
}

// open: the operation takes no token at all.
func (o openAPIOperation) open() bool { return len(o.Security) == 1 && len(o.Security[0]) == 0 }

type openAPIResponse struct {
	Ref     string `json:"$ref"`
	Content map[string]struct {
		Schema any `json:"schema"`
	} `json:"content"`
}

// UnmarshalJSON resolves the references to shared responses and parameters.
func (d *openAPIDoc) UnmarshalJSON(b []byte) error {
	type plain openAPIDoc
	if err := json.Unmarshal(b, (*plain)(d)); err != nil {
		return err
	}
	for path, ops := range d.Paths {
		for method, op := range ops {
			for code, r := range op.Responses {
				if r.Ref != "" {
					x, ok := d.Components.Responses[strings.TrimPrefix(r.Ref, "#/components/responses/")]
					if !ok {
						return fmt.Errorf("%s %s: unresolved %s", method, path, r.Ref)
					}
					op.Responses[code] = x
				}
			}
			for i, p := range op.Parameters {
				if p.Ref != "" {
					x, ok := d.Components.Parameters[strings.TrimPrefix(p.Ref, "#/components/parameters/")]
					if !ok {
						return fmt.Errorf("%s %s: unresolved %s", method, path, p.Ref)
					}
					op.Parameters[i] = x
				}
			}
		}
	}
	return nil
}

// typ is the parameter's type; a named schema counts as a string (enums).
func (p openAPIParameter) typ() string {
	if t, ok := p.Schema["type"].(string); ok {
		return t
	}
	return "string"
}

func loadOpenAPI(t *testing.T) openAPIDoc {
	t.Helper()
	raw, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc openAPIDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// assertAPIResponseMatchesSchema checks a real GET response against the
// OpenAPI schema. It supports the constructs this spec uses; a new construct
// fails loudly instead of being silently ignored.
func assertAPIResponseMatchesSchema(t *testing.T, e *env, token, path string) {
	t.Helper()
	doc := loadOpenAPI(t)
	op, ok := doc.Paths[path]["get"]
	if !ok {
		t.Fatalf("openapi has no GET %s", path)
	}
	schema := op.Responses["200"].Content["application/json"].Schema
	code, body := apiCall(t, e, token, "GET", path)
	if code != 200 {
		t.Fatalf("GET %s = %d, want 200: %s", path, code, body)
	}
	var value any
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		t.Fatalf("GET %s: invalid JSON: %v", path, err)
	}
	if err := checkSchema(doc, schema, value, "$"); err != nil {
		t.Errorf("GET %s does not match OpenAPI: %v\n%s", path, err, body)
	}
}

func checkSchema(doc openAPIDoc, rawSchema, value any, where string) error {
	schema, ok := rawSchema.(map[string]any)
	if !ok {
		return fmt.Errorf("%s: schema is not an object: %T", where, rawSchema)
	}
	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		target, ok := doc.Components.Schemas[name]
		if !ok || name == ref {
			return fmt.Errorf("%s: unresolved schema reference %q", where, ref)
		}
		return checkSchema(doc, target, value, where)
	}
	if nullable, _ := schema["nullable"].(bool); value == nil {
		if nullable {
			return nil
		}
		return fmt.Errorf("%s: null is not allowed", where)
	}
	if parts, ok := schema["allOf"].([]any); ok {
		for _, part := range parts {
			if err := checkSchema(doc, part, value, where); err != nil {
				return err
			}
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		match := false
		for _, allowed := range enum {
			match = match || fmt.Sprint(allowed) == fmt.Sprint(value)
		}
		if !match {
			return fmt.Errorf("%s: %v is not in enum %v", where, value, enum)
		}
	}
	switch typ, _ := schema["type"].(string); typ {
	case "", "number":
		if typ == "number" {
			if _, ok := value.(float64); !ok {
				return fmt.Errorf("%s: want number, got %T", where, value)
			}
		}
	case "integer":
		f, ok := value.(float64)
		if !ok || math.Trunc(f) != f {
			return fmt.Errorf("%s: want integer, got %v (%T)", where, value, value)
		}
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("%s: want string, got %T", where, value)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s: want boolean, got %T", where, value)
		}
	case "array":
		items, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s: want array, got %T", where, value)
		}
		itemSchema, hasItems := schema["items"]
		if hasItems {
			for i, item := range items {
				if err := checkSchema(doc, itemSchema, item, fmt.Sprintf("%s[%d]", where, i)); err != nil {
					return err
				}
			}
		}
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: want object, got %T", where, value)
		}
		if required, ok := schema["required"].([]any); ok {
			for _, name := range required {
				if _, present := obj[fmt.Sprint(name)]; !present {
					return fmt.Errorf("%s: required field %q is missing", where, name)
				}
			}
		}
		if props, ok := schema["properties"].(map[string]any); ok {
			for name, propSchema := range props {
				if v, present := obj[name]; present {
					if err := checkSchema(doc, propSchema, v, where+"."+name); err != nil {
						return err
					}
				}
			}
		}
	default:
		return fmt.Errorf("%s: unsupported OpenAPI type %q", where, typ)
	}
	return nil
}
