package driver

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
