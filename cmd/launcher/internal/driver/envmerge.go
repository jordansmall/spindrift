package driver

import (
	"encoding/json"
	"errors"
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

// Apply returns into, the current value of m.Into, with m.Env's value content
// set under m.Key. Content that is not a JSON object is an error naming the
// env var and never quoting the value, which may hold a credential.
func (m EnvMerge) Apply(into, content string) (string, error) {
	merge, err := jsonObject(content)
	if err != nil {
		return "", fmt.Errorf("%s must be a JSON object", m.Env)
	}
	base := map[string]json.RawMessage{}
	if into != "" {
		if base, err = jsonObject(into); err != nil {
			return "", fmt.Errorf("%s must be a JSON object to merge %s into", m.Into, m.Env)
		}
	}
	raw, err := json.Marshal(merge)
	if err != nil {
		return "", fmt.Errorf("%s: %w", m.Env, err)
	}
	base[m.Key] = raw
	out, err := json.Marshal(base)
	if err != nil {
		return "", fmt.Errorf("%s: %w", m.Into, err)
	}
	return string(out), nil
}

// jsonObject decodes s as a JSON object; null decodes to a nil map, so it is
// rejected with the other non-objects.
func jsonObject(s string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &obj); err != nil {
		return nil, errors.New("not a JSON object")
	}
	if obj == nil {
		return nil, errors.New("not a JSON object")
	}
	return obj, nil
}

// EnvMergesFor returns the named Driver's env merges from its Descriptor. An
// empty name defaults to "claude", as New does.
func (s *Set) EnvMergesFor(name string) []EnvMerge {
	d, _ := s.DescriptorFor(orDefault(name))
	return d.EnvMerges
}
