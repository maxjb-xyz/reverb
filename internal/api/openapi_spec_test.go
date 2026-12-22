package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// apiSpec is openapi.yaml as the tests read it, and a validator for the part of
// OpenAPI 3.0 schemas it uses. It is stricter than OpenAPI: a field, status or
// header the spec doesn't mention is an error, because the point is to notice
// when a handler and the spec part ways.
type apiSpec struct {
	doc map[string]any
	ops map[string]*specOp // by operationId
}

type specOp struct {
	id, method, path string
	raw              map[string]any
	params           []map[string]any
	responses        map[string]any
}

type object = map[string]any

func loadSpec(t *testing.T) *apiSpec {
	t.Helper()
	s := &apiSpec{ops: map[string]*specOp{}}
	if err := yaml.Unmarshal(openapiSpec, &s.doc); err != nil {
		t.Fatalf("openapi.yaml: %v", err)
	}
	for path, item := range s.doc["paths"].(object) {
		for method, raw := range item.(object) {
			if !slices.Contains([]string{"get", "head", "post", "put", "patch", "delete"}, method) {
				t.Fatalf("%s: %q is not a method. Give each operation its own parameters.", path, method)
			}
			op := &specOp{method: strings.ToUpper(method), path: path, raw: raw.(object)}
			op.id, _ = op.raw["operationId"].(string)
			if op.id == "" {
				t.Fatalf("%s %s has no operationId", op.method, path)
			}
			if other := s.ops[op.id]; other != nil {
				t.Fatalf("operationId %s is used by %s %s and %s %s", op.id, other.method, other.path, op.method, path)
			}
			params, _ := op.raw["parameters"].([]any)
			for _, p := range params {
				op.params = append(op.params, s.resolve(t, p))
			}
			op.responses, _ = op.raw["responses"].(object)
			s.ops[op.id] = op
		}
	}
	return s
}

// sortedOps lists the operations in a stable order.
func (s *apiSpec) sortedOps() []*specOp {
	out := slices.Collect(maps.Values(s.ops))
	slices.SortFunc(out, func(a, b *specOp) int { return strings.Compare(a.id, b.id) })
	return out
}

func (o *specOp) public() bool {
	sec, ok := o.raw["security"].([]any)
	return ok && len(sec) == 0
}

// capabilities is what the caller must be allowed to do. The first one is
// checked by the route, before the handler runs.
func (o *specOp) capabilities() []string {
	var out []string
	list, _ := o.raw["x-required-capabilities"].([]any)
	for _, c := range list {
		out = append(out, c.(string))
	}
	return out
}

// find follows a local $ref. ok is false when it leads nowhere.
func (s *apiSpec) find(ref string) (object, bool) {
	var at any = s.doc
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		m, ok := at.(object)
		if !ok {
			return nil, false
		}
		at = m[part]
	}
	m, ok := at.(object)
	return m, ok
}

func (s *apiSpec) resolve(t *testing.T, v any) object {
	t.Helper()
	m, ok := v.(object)
	if !ok {
		t.Fatalf("not an object: %v", v)
	}
	if ref, ok := m["$ref"].(string); ok {
		if m, ok = s.find(ref); !ok {
			t.Fatalf("%s leads nowhere", ref)
		}
	}
	return m
}

// match says whether a concrete path belongs to the operation.
func (o *specOp) match(path string) bool {
	re := regexp.MustCompile(`\\\{\w+\\\}`).ReplaceAllString(regexp.QuoteMeta(o.path), `[^/]+`)
	return regexp.MustCompile("^" + re + "$").MatchString(path)
}

// response finds what the spec says about a status, or nil.
func (s *apiSpec) response(t *testing.T, o *specOp, status int) object {
	t.Helper()
	r, ok := o.responses[fmt.Sprint(status)]
	if !ok {
		return nil
	}
	return s.resolve(t, r)
}

// checkResponse compares an answer with the spec and returns what is wrong.
func (s *apiSpec) checkResponse(t *testing.T, o *specOp, status int, header http.Header, body []byte) []string {
	t.Helper()
	r := s.response(t, o, status)
	if r == nil {
		return []string{fmt.Sprintf("status %d is not in the spec", status)}
	}
	var bad []string
	documented, _ := r["headers"].(object)
	for _, h := range []string{headerTotal, qualityHeader, "Retry-After"} {
		if _, ok := documented[h]; header.Get(h) != "" && !ok {
			bad = append(bad, fmt.Sprintf("status %d sends %s, which is not in the spec", status, h))
		}
	}
	content, _ := r["content"].(object)
	if len(content) == 0 {
		if o.method != http.MethodHead && len(body) > 0 && strings.Contains(header.Get("Content-Type"), "json") {
			bad = append(bad, fmt.Sprintf("status %d has a body, the spec says none: %s", status, body))
		}
		return bad
	}
	got, _, _ := strings.Cut(header.Get("Content-Type"), ";")
	kind, media := matchMedia(content, got)
	if media == nil {
		return append(bad, fmt.Sprintf("status %d is %q, the spec says %v", status, got, slices.Collect(maps.Keys(content))))
	}
	switch kind {
	case "application/json":
		return append(bad, s.checkJSON(media["schema"], body)...)
	case "text/event-stream":
		events := sseData(body)
		if len(events) == 0 {
			bad = append(bad, "no events to check")
		}
		for _, ev := range events {
			bad = append(bad, s.checkJSON(media["x-sse-data"], []byte(ev))...)
		}
	}
	return bad
}

func matchMedia(content object, got string) (string, object) {
	for kind, m := range content {
		prefix, any := strings.CutSuffix(kind, "*")
		if kind == got || (any && strings.HasPrefix(got, prefix)) {
			return kind, m.(object)
		}
	}
	return "", nil
}

// sseData returns the data of each event. Anything but data lines ends up as an
// event of its own that no schema accepts.
func sseData(body []byte) []string {
	var out []string
	for _, ev := range strings.Split(strings.TrimSpace(string(body)), "\n\n") {
		if ev != "" {
			out = append(out, strings.TrimPrefix(ev, "data: "))
		}
	}
	return out
}

func (s *apiSpec) checkJSON(schema any, body []byte) []string {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return []string{fmt.Sprintf("not JSON: %v: %.200s", err, body)}
	}
	return s.check(schema, v, "$")
}

// schemaWords are the schema keywords check understands. TestSpecSchemas fails
// on any other, so nothing in the spec goes unchecked without a word.
var schemaWords = []string{
	"$ref", "type", "format", "nullable", "enum", "pattern", "minimum", "maximum", "minItems", "maxItems",
	"maxLength", "items", "properties", "required", "additionalProperties", "allOf", "oneOf",
	"description", "example", "default",
}

// check validates v, decoded JSON, and returns what is wrong with it.
func (s *apiSpec) check(schema, v any, at string) []string {
	sc, _ := schema.(object)
	if ref, ok := sc["$ref"].(string); ok {
		target, ok := s.find(ref)
		if !ok {
			return []string{at + ": " + ref + " leads nowhere"}
		}
		return s.check(target, v, at)
	}
	fail := func(format string, args ...any) []string {
		return []string{at + ": " + fmt.Sprintf(format, args...)}
	}
	if v == nil {
		if sc["nullable"] == true || (sc["type"] == nil && sc["oneOf"] == nil && sc["allOf"] == nil) {
			return nil
		}
		return fail("is null")
	}
	if all, ok := sc["allOf"].([]any); ok {
		// Only used to make a reference nullable.
		var bad []string
		for _, sub := range all {
			bad = append(bad, s.check(sub, v, at)...)
		}
		return bad
	}
	if one, ok := sc["oneOf"].([]any); ok {
		var bad []string
		fits := 0
		for _, sub := range one {
			if b := s.check(sub, v, at); len(b) == 0 {
				fits++
			} else {
				bad = append(bad, b...)
			}
		}
		if fits != 1 {
			return append(fail("fits %d of the oneOf schemas", fits), bad...)
		}
		return nil
	}
	if enum, ok := sc["enum"].([]any); ok && !slices.Contains(enum, v) {
		return fail("%v is not one of %v", v, enum)
	}
	switch sc["type"] {
	case nil:
		return nil
	case "string":
		str, ok := v.(string)
		if !ok {
			return fail("%v is not a string", v)
		}
		if p, ok := sc["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(str) {
			return fail("%q does not match %s", str, p)
		}
		if n, ok := number(sc["maxLength"]); ok && float64(len([]rune(str))) > n {
			return fail("longer than %v", n)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fail("%v is not a boolean", v)
		}
	case "integer", "number":
		n, ok := v.(float64)
		if !ok {
			return fail("%v is not a number", v)
		}
		if sc["type"] == "integer" && n != math.Trunc(n) {
			return fail("%v is not a whole number", n)
		}
		if lo, ok := number(sc["minimum"]); ok && n < lo {
			return fail("%v is under %v", n, lo)
		}
		if hi, ok := number(sc["maximum"]); ok && n > hi {
			return fail("%v is over %v", n, hi)
		}
	case "array":
		list, ok := v.([]any)
		if !ok {
			return fail("%v is not an array", v)
		}
		if lo, ok := number(sc["minItems"]); ok && float64(len(list)) < lo {
			return fail("fewer than %v items", lo)
		}
		if hi, ok := number(sc["maxItems"]); ok && float64(len(list)) > hi {
			return fail("more than %v items", hi)
		}
		var bad []string
		for i, item := range list {
			bad = append(bad, s.check(sc["items"], item, fmt.Sprintf("%s[%d]", at, i))...)
		}
		return bad
	case "object":
		m, ok := v.(object)
		if !ok {
			return fail("%v is not an object", v)
		}
		var bad []string
		props, _ := sc["properties"].(object)
		required, _ := sc["required"].([]any)
		for _, name := range required {
			if _, ok := m[name.(string)]; !ok {
				bad = append(bad, fail("%s is missing", name)...)
			}
		}
		for name, field := range m {
			sub, known := props[name]
			if !known {
				sub, known = sc["additionalProperties"]
				if sub == true {
					continue
				}
			}
			if !known {
				bad = append(bad, fail("%s is not in the spec", name)...)
				continue
			}
			bad = append(bad, s.check(sub, field, at+"."+name)...)
		}
		return bad
	default:
		return fail("unknown type %v", sc["type"])
	}
	return nil
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

// Whether the validator notices what it is there to notice.
func TestSpecValidator(t *testing.T) {
	s := &apiSpec{}
	if err := yaml.Unmarshal([]byte(`
components:
  schemas:
    Thing:
      type: object
      properties:
        id: { type: string, pattern: "^[a-z]+$" }
        n: { type: integer, minimum: 1 }
        kind: { type: string, enum: [a, b] }
        list: { type: array, items: { $ref: "#/components/schemas/Thing" } }
        maybe: { type: string, nullable: true }
        self: { type: object, nullable: true, allOf: [{ $ref: "#/components/schemas/Thing" }] }
        any: {}
        counts: { type: object, additionalProperties: { type: integer } }
      required: [id]
    Either:
      oneOf: [{ $ref: "#/components/schemas/Thing" }, { type: object, properties: { x: { type: string } }, required: [x] }]
`), &s.doc); err != nil {
		t.Fatal(err)
	}
	thing, either := object{"$ref": "#/components/schemas/Thing"}, object{"$ref": "#/components/schemas/Either"}
	for _, tc := range []struct {
		schema object
		body   string
		want   string // part of the complaint; empty when it is fine
	}{
		{thing, `{"id":"x","n":2,"kind":"a","list":[{"id":"y"}],"maybe":null,"self":null,"any":[1],"counts":{"q":1}}`, ""},
		{thing, `{"id":"x","self":{"id":"y"},"any":null}`, ""},
		{thing, `{}`, "id is missing"},
		{thing, `{"id":null}`, "$.id: is null"},
		{thing, `{"id":"X"}`, "does not match"},
		{thing, `{"id":"x","n":1.5}`, "whole number"},
		{thing, `{"id":"x","n":0}`, "under"},
		{thing, `{"id":"x","kind":"c"}`, "not one of"},
		{thing, `{"id":"x","list":null}`, "$.list: is null"},
		{thing, `{"id":"x","list":[{}]}`, "$.list[0]: id is missing"},
		{thing, `{"id":"x","self":{}}`, "$.self: id is missing"},
		{thing, `{"id":"x","extra":1}`, "extra is not in the spec"},
		{thing, `{"id":"x","counts":{"q":"1"}}`, "not a number"},
		{either, `{"x":"1"}`, ""},
		{either, `{"y":"1"}`, "fits 0"},
		{object{"$ref": "#/components/schemas/Gone"}, `{}`, "leads nowhere"},
	} {
		got := strings.Join(s.checkJSON(tc.schema, []byte(tc.body)), "; ")
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.body, got, tc.want)
		}
	}
}
