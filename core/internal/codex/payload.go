package codex

import "encoding/json"

// These accessors tolerate missing or differently typed fields in versioned
// app-server payloads. Their zero-value fallbacks are intentional; they are not
// validators for privileged operations or replacements for Call's result errors.

// Raw is a decoded JSON object with helpers for the loosely typed item
// payloads Codex sends.
type Raw map[string]json.RawMessage

// Decode parses a JSON object; invalid input yields an empty Raw.
func Decode(data []byte) Raw {
	var r Raw
	if json.Unmarshal(data, &r) != nil {
		return Raw{}
	}
	return r
}

// Str returns a string field ("" when absent or not a string).
func (r Raw) Str(key string) string {
	var s string
	_ = json.Unmarshal(r[key], &s)
	return s
}

// Obj returns an object field.
func (r Raw) Obj(key string) Raw {
	if v, ok := r[key]; ok {
		return Decode(v)
	}
	return Raw{}
}

// Int returns a numeric field (0 when absent).
func (r Raw) Int(key string) int64 {
	var n float64
	_ = json.Unmarshal(r[key], &n)
	return int64(n)
}

// List returns an array of objects.
func (r Raw) List(key string) []Raw {
	var items []json.RawMessage
	_ = json.Unmarshal(r[key], &items)
	out := make([]Raw, 0, len(items))
	for _, it := range items {
		out = append(out, Decode(it))
	}
	return out
}

func boolOf(raw json.RawMessage) bool {
	var b bool
	return json.Unmarshal(raw, &b) == nil && b
}

// Strings reads a field that is a list of strings.
func (r Raw) Strings(key string) []string {
	var out []string
	_ = json.Unmarshal(r[key], &out)
	return out
}

// JSON re-encodes one field ("null" when absent).
func (r Raw) JSON(key string) string {
	if v, ok := r[key]; ok {
		return string(v)
	}
	return "null"
}

// Has reports whether the field is present and not null.
func (r Raw) Has(key string) bool {
	v, ok := r[key]
	return ok && string(v) != "null"
}
