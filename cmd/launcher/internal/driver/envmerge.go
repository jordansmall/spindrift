package driver

import (
	"encoding/json"
	"fmt"
)

// EnvMerge declares that the Box parses the Env var's value as a JSON object
// and sets it under Key in the JSON-object value of the baked Into env var.
type EnvMerge struct {
	// Env is the env var holding the JSON object to merge.
	Env string `json:"env"`
	// Into is the baked env var whose JSON object receives it.
	Into string `json:"into"`
	// Key is the key under which Env's object is set in Into's object.
	Key string `json:"key"`
}

// Check reports whether content is a JSON object, with the error Apply gives.
// It lets preflight reject a bad value before any Box starts.
func (m EnvMerge) Check(content string) error {
	if _, ok := jsonObject(content); !ok {
		return m.errNotObject()
	}
	return nil
}

// Apply returns into, the current value of m.Into, with m.Env's value content
// set under m.Key. Content that is not a JSON object is an error naming the
// env var and never quoting the value, which may hold a credential.
func (m EnvMerge) Apply(into, content string) (string, error) {
	merge, ok := jsonObject(content)
	if !ok {
		return "", m.errNotObject()
	}
	base := map[string]json.RawMessage{}
	if into != "" {
		if base, ok = jsonObject(into); !ok {
			return "", fmt.Errorf("%s must be a JSON object to merge %s into", m.Into, m.Env)
		}
	}
	// Marshalling a just-decoded map of RawMessage cannot fail.
	raw, _ := json.Marshal(merge)
	base[m.Key] = raw
	out, _ := json.Marshal(base)
	return string(out), nil
}

// jsonObject decodes s as a JSON object; null decodes to a nil map, so it is
// rejected with the other non-objects.
func jsonObject(s string) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

// EnvMergesFor returns the named Driver's env merges from its Descriptor. An
// empty name defaults to "claude", as New does.
func (s *Set) EnvMergesFor(name string) []EnvMerge {
	d, _ := s.DescriptorFor(orDefault(name)) // unknown name: no merges
	return d.EnvMerges
}

func (m EnvMerge) errNotObject() error {
	return fmt.Errorf("%s must be a JSON object", m.Env)
}
