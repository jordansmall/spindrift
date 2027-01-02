package inputdoc

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ErrConfigInvalid marks an error the launcher reports with exitcode.ConfigInvalid.
var ErrConfigInvalid = errors.New("config-invalid")

// configInvalidError keeps its own message while matching ErrConfigInvalid.
type configInvalidError struct{ msg string }

func (e configInvalidError) Error() string { return e.msg }
func (e configInvalidError) Unwrap() error { return ErrConfigInvalid }

// AmbientKnobError rejects every non-secret schema knob present in env (ADR
// 0020: the knob env var is gone, the document and flags carry the value).
// Secrets and non-knob plumbing are not SchemaFlags rows, so they pass.
// The error matches ErrConfigInvalid.
func AmbientKnobError(env map[string]string) error {
	var lines []string
	for _, e := range SchemaFlags {
		v, ok := env[e.Env]
		if !ok || (v == "" && !e.EmptyIsSetting()) {
			continue
		}
		// A launcherIgnores knob's flag is inert (see FlagEntry), so its
		// settings path is the only real migration target;
		// nix/checks/schema-drift.nix pins flakeOption = true on every such
		// knob, which lib/renderers.nix turns into a settings path (#3698).
		equiv := e.SettingsPath
		if !e.LauncherIgnores && e.Flag != "" {
			equiv = "--" + e.Flag
			if e.SettingsPath != "" {
				equiv += " or " + e.SettingsPath
			}
		}
		if v == "" {
			v = `""`
		}
		lines = append(lines, fmt.Sprintf("%s=%s set in environment — knob env vars are not read; use %s", e.Env, v, equiv))
	}
	if len(lines) == 0 {
		return nil
	}
	return configInvalidError{strings.Join(lines, "\n")}
}

// Resolved is the Launcher input resolved once from args, document and
// environment: the typed knobs and the document's artifacts.
type Resolved struct {
	Knobs     Knobs
	Artifacts Artifacts

	// Drivers is the document's raw Driver rows, nil when it carries none.
	Drivers json.RawMessage

	// Backends is the document's raw backend rows, nil when it carries none.
	Backends json.RawMessage

	src knobResolver
}

// Resolve applies flag > document settings > schema default to every schema
// knob. It is a pure function of its inputs: env is read only for the ambient
// check, secrets and plumbing. An ambient knob returns AmbientKnobError, which
// matches ErrConfigInvalid via errors.Is; flag-parse errors do not.
// args holds schema-flag tokens only, as scanFlags classifies them: any other
// token is an error. Secret knobs (Knobs.GhToken and the like) come from env
// only, so a caller resolves the --*-file/--*-cmd secret flags into env first.
func Resolve(args []string, doc *Document, env map[string]string) (Resolved, error) {
	if err := AmbientKnobError(env); err != nil {
		return Resolved{}, err
	}
	explicit, err := scanSchemaFlags(args)
	if err != nil {
		return Resolved{}, err
	}
	var settings map[string]string
	var artifacts Artifacts
	var drivers, backends json.RawMessage
	if doc != nil {
		settings, artifacts, drivers, backends = doc.Settings, doc.Artifacts, doc.Drivers, doc.Backends
	}
	src := knobResolver{explicit: explicit, settings: settings, env: env}
	return Resolved{Knobs: LoadKnobs(src), Artifacts: artifacts, Drivers: drivers, Backends: backends, src: src}, nil
}

// Source is the KnobSource Resolve loaded Knobs from, for a caller that wraps
// it to override a tier (Secret, HostGitConfig) with state read after Resolve.
func (r Resolved) Source() KnobSource { return r.src }

// Setting returns the loaded document's settings value for key and whether the
// document carries it.
func (r Resolved) Setting(key string) (string, bool) {
	v, ok := r.src.settings[key]
	return v, ok
}

// Flag returns the value an explicit flag gave the knob, never the document or
// default tier, for knobs that must carry only what the operator set at
// dispatch time (issue #3171). ok follows EmptyIsSetting.
func (r Resolved) Flag(env string) (string, bool) { return r.src.flag(env) }

// FlagArgs re-renders the explicit flags as argv for a child launcher, so it
// sees the same configuration without tripping AmbientKnobError. A
// LauncherIgnores knob is dropped: its flag is inert. Order follows
// SchemaFlags.
func (r Resolved) FlagArgs() []string {
	var args []string
	for _, e := range SchemaFlags {
		v, ok := r.src.flag(e.Env)
		if !ok || e.LauncherIgnores {
			continue
		}
		args = append(args, e.Argv(v)...)
	}
	return args
}

// LookupSchemaFlag returns the SchemaFlags row a "--name" token spells, by its
// flag, alias or deprecated alias. Secret --*-file/--*-cmd flags are not rows.
// It scans SchemaFlags per call rather than caching so a test that swaps the
// table sees its own rows.
func LookupSchemaFlag(arg string) (FlagEntry, bool) {
	name, ok := strings.CutPrefix(arg, "--")
	if !ok || name == "" {
		return FlagEntry{}, false
	}
	for _, e := range SchemaFlags {
		if name == e.Flag || name == e.Alias || name == e.DeprecatedAlias {
			return e, true
		}
	}
	return FlagEntry{}, false
}

// BoxEnv resolves one BOX_ENV_VARS forwarding name: a schema knob through
// src.String, any other name as a secret through src.Secret so a caller can
// answer it live.
func BoxEnv(src KnobSource, name string) string {
	if _, ok := SchemaFlag(name); ok {
		return src.String(name)
	}
	return src.Secret(name)
}

// CheckSchemaFlags reports the first malformed or non-schema token;
// parseFlags calls it so a bad flag fails before any secret command, verb or
// document check; preDispatchVerb uses it to name no verb for a bad flag.
func CheckSchemaFlags(args []string) error {
	_, err := scanSchemaFlags(args)
	return err
}

// scanSchemaFlags parses schema-flag tokens already classified by scanFlags: it
// returns the explicit flag values keyed by knob env (a bool is "1" or "" for
// off), and errors on any token that is not a schema flag.
func scanSchemaFlags(args []string) (explicit map[string]string, err error) {
	explicit = map[string]string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasEquals := strings.Cut(arg, "=")
		if e, ok := LookupSchemaFlag(name); ok && e.Kind == "bool" {
			on := !hasEquals
			if hasEquals && value != "" {
				b, perr := strconv.ParseBool(value)
				if perr != nil {
					return nil, fmt.Errorf("flag %s: invalid boolean value %q", name, value)
				}
				on = b
			}
			explicit[e.Env] = ""
			if on {
				explicit[e.Env] = "1"
			}
			continue
		}
		if e, ok := LookupSchemaFlag(arg); ok {
			i++
			if i >= len(args) {
				return nil, fmt.Errorf("flag %s requires a value", arg)
			}
			explicit[e.Env] = args[i]
			continue
		}
		return nil, fmt.Errorf("token %q is not a schema flag", arg)
	}
	return explicit, nil
}

// knobResolver is the KnobSource over the flag, document and schema-default
// tiers; env serves secrets.
type knobResolver struct {
	explicit map[string]string
	settings map[string]string
	env      map[string]string
}

// flag returns the explicit flag value for key when it counts as set.
func (k knobResolver) flag(key string) (string, bool) {
	v, ok := k.explicit[key]
	e, _ := SchemaFlag(key)
	return v, ok && (v != "" || e.EmptyIsSetting())
}

// fallback is the document value when it carries key (even empty: an empty
// bool is off and an empty emptyDisables knob is its disabled state), else
// the schema default.
func (k knobResolver) fallback(key string) string {
	if v, ok := k.settings[key]; ok {
		return v
	}
	return SchemaDefault(key)
}

func (k knobResolver) String(key string) string {
	if v, ok := k.flag(key); ok {
		return v
	}
	return k.fallback(key)
}

func (k knobResolver) PositiveInt(key string) int {
	if n, err := strconv.Atoi(k.explicit[key]); err == nil && n > 0 {
		return n
	}
	n, _ := strconv.Atoi(k.fallback(key))
	return n
}

func (k knobResolver) NonnegInt(key string) int {
	if n, err := strconv.Atoi(k.explicit[key]); err == nil && n >= 0 {
		return n
	}
	n, _ := strconv.Atoi(k.fallback(key))
	return n
}

func (k knobResolver) NonnegFloat(key string) float64 {
	// Must match promptassembly.ParseNonnegBudgetUSD, which inputdoc cannot
	// import (leaf package, narrow vendored filesets); infinities are rejected
	// per issue #6029.
	if n, err := strconv.ParseFloat(k.explicit[key], 64); err == nil && n >= 0 && !math.IsInf(n, 0) {
		return n
	}
	n, _ := strconv.ParseFloat(k.fallback(key), 64)
	return n
}

func (k knobResolver) Secret(key string) string { return k.env[key] }

// HostGitConfig answers only the flag/document/default tiers: the host git
// config fallback shells out, so the caller layers it on an empty result.
func (k knobResolver) HostGitConfig(key string) string { return k.String(key) }
