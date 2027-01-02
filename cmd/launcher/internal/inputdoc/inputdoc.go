// Package inputdoc reads and resolves the nix-rendered Launcher input
// document (ADR 0020). The Launcher and the Daemon each wrap it in their own
// adapter, since each has its own extra document sections.
package inputdoc

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"time"
)

// Document mirrors the nix-rendered Launcher input document (ADR 0020). It
// is hand-written, and the mkharness-defaults drift gate in
// nix/checks/equivalence.nix greps hand-picked keys only.
type Document struct {
	Settings  map[string]string `json:"settings"`
	Artifacts Artifacts         `json:"artifacts"`
	// Drivers holds the Driver rows from Connectors (ADR 0073), kept raw so this
	// package stays a leaf. When absent, the generated Descriptors are the fallback.
	Drivers json.RawMessage `json:"drivers,omitempty"`
	// Backends holds the backend rows from network Connectors (ADR 0073), raw
	// for the same reason. When absent, the generated registry is the fallback.
	Backends json.RawMessage `json:"backends,omitempty"`
}

// Load reads and parses the Launcher input document at path.
func Load(path string) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read input document %s: %w", path, err)
	}
	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse input document %s: %w", path, err)
	}
	return &doc, nil
}

// Lookup resolves one schema knob: ambient env first, then the document's
// settings, warning when env beats a document value (ADR 0020). d may be nil.
// Unlike Setting, an empty document value always means unset.
func (d *Document) Lookup(envVar string, stderr io.Writer) (string, bool) {
	if v := os.Getenv(envVar); v != "" {
		if d != nil {
			if docVal, ok := d.Settings[envVar]; ok && docVal != "" {
				fmt.Fprintf(stderr, "%s=%s set in environment — knob env overrides are deprecated; use the --input document's settings.%s\n", envVar, v, envVar)
			}
		}
		return v, true
	}
	if d != nil {
		if v, ok := d.Settings[envVar]; ok && v != "" {
			return v, true
		}
	}
	return "", false
}

// Setting returns the document's value for key and whether it counts as a
// setting: an empty value counts only per FlagEntry.EmptyIsSetting (Nix
// renders a bool's false as ""). d may be nil.
func (d *Document) Setting(key string) (string, bool) {
	if d == nil {
		return "", false
	}
	v, ok := d.Settings[key]
	if !ok {
		return "", false
	}
	e, _ := SchemaFlag(key)
	return v, v != "" || e.EmptyIsSetting()
}

// Resolve wraps Lookup for knobs that must have a value: the default lives
// in the schema and travels in the document, so a knob absent from both is a
// configuration error, not a silent default.
func (d *Document) Resolve(envVar string, stderr io.Writer) (string, error) {
	if v, ok := d.Lookup(envVar, stderr); ok {
		return v, nil
	}
	return "", MissingValueError(envVar)
}

// MissingValueError is the configuration error for a required knob found in
// neither the environment nor the --input document. Resolve and the daemon's
// document-first resolution share it so the two cannot word it differently.
func MissingValueError(envVar string) error {
	return fmt.Errorf("no value for %s (not in environment or --input document settings)", envVar)
}

// ResolveOptional wraps Lookup for knobs whose schema default is itself the
// empty string — absent-from-both is the normal case, not a configuration
// error — while still keeping Lookup's ambient-env-wins provenance warning.
func (d *Document) ResolveOptional(envVar string, stderr io.Writer) string {
	v, _ := d.Lookup(envVar, stderr)
	return v
}

// ParseInt parses raw as a base-10 integer no smaller than min. label names
// the constraint (e.g. "positive integer") and must read correctly before both
// "got %q" (unparsable) and "got %d" (out of range).
func ParseInt(name, label, raw string, min int) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a %s, got %q", name, label, raw)
	}
	if n < min {
		return 0, fmt.Errorf("%s must be a %s, got %d", name, label, n)
	}
	return n, nil
}

// ParseDuration parses raw with time.ParseDuration, then rejects a result
// below min, mirroring ParseInt (with %v, so the diagnostic reads "500ms"
// rather than nanoseconds).
func ParseDuration(name, label, raw string, min time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a %s, got %q", name, label, raw)
	}
	if d < min {
		return 0, fmt.Errorf("%s must be a %s, got %v", name, label, d)
	}
	return d, nil
}

// SchemaDefault returns key's schema default, or "" when the knob has none or
// is secret.
func SchemaDefault(key string) string {
	e, _ := SchemaFlag(key)
	return e.Dflt
}

// IsDaemonOnly reports whether key is a knob only the daemon reads
// (launcherIgnores in lib/env-schema.nix).
func IsDaemonOnly(key string) bool {
	e, _ := SchemaFlag(key)
	return e.LauncherIgnores
}

// DaemonOnlyKnobs returns the daemon-only knob env names, sorted, for the
// daemon's guard tests to walk.
func DaemonOnlyKnobs() []string {
	var out []string
	for _, e := range SchemaFlags {
		if e.LauncherIgnores {
			out = append(out, e.Env)
		}
	}
	sort.Strings(out)
	return out
}

// DriverWarnedEnv names the marker env var a daemon sets on its children after
// warning about an ambient DRIVER. Children re-source harness.env, which
// restores that DRIVER, so only a marker can tell them the warning was given.
const DriverWarnedEnv = "SPINDRIFT_DRIVER_WARNED"

// DriverWarned reads the DriverWarnedEnv marker.
func DriverWarned() string { return os.Getenv(DriverWarnedEnv) }

// DriverMarker is the DriverWarnedEnv value for an (ambient, baked) pair. It
// names both so a child baking a different Driver than the daemon still warns.
func DriverMarker(ambient, baked string) string { return ambient + "/" + baked }

// ResolveDriver returns the Driver to use and a warning when an ambient DRIVER
// disagrees with the baked one (ADR 0064). The baked one wins: otherwise the
// host would parse a Pass log as one Driver while the image runs another.
func ResolveDriver(baked, ambient, warned string) (driver, warning string) {
	if baked == "" {
		return ambient, ""
	}
	if ambient != "" && ambient != baked && warned != DriverMarker(ambient, baked) {
		warning = fmt.Sprintf("DRIVER=%s set in environment — differs from the baked Driver %s; using the baked Driver\n", ambient, baked)
	}
	return baked, warning
}
