package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorhost"
)

// The refusals of a -connector flake. Each fires before quickstart prompts for
// or writes anything.
var (
	errNoConnectorData         = errors.New("flake exports no `connectorData` output")
	errFirstPartyConnectorName = errors.New("Connector name is a first-party backend name")
	errBadConnectorName        = errors.New("Connector name is not a valid identifier")
	errNoBackendRow            = errors.New("Connector declares no backend row")
	errBadAxes                 = errors.New("Connector declares invalid axes")
	errUnknownKnobKey          = errors.New("backend field names no knob it may use")
	errKnobNoEnv               = errors.New("backend field names a knob with no env")
	errBadKnobEnv              = errors.New("knob env is not an upper-case env name")
	errBadKnobDefault          = errors.New("knob default holds a control or format character")
	errBadPlainText            = errors.New("Connector text holds a control or format character")
	errReservedConnectorName   = errors.New("Connector name is an input the Consumer flake already declares")
	errNoGitRemote             = errors.New("forge-axis Connector declares no `gitRemote`")
)

// connectorNamePattern is what the name becomes: a Nix attribute name
// (`inputs.<name>`) and the stem core upper-cases into the axis signal and
// credential variable (backend.ThirdPartySignal), so lowercase, digits and `-`.
var connectorNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// reservedConnectorNames are the inputs quickstart's Consumer flake template
// declares itself (plus `self`), so a Connector input of the same name would
// duplicate the attribute.
var reservedConnectorNames = []string{"nixpkgs", "flake-parts", "spindrift", "self"}

// hiddenRune is a rune that can hide or reorder text on a terminal: a control
// character, or a format character such as a bidi override (category Cf).
func hiddenRune(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }

// knobEnvPattern is a name safe to write as a harness.env assignment.
var knobEnvPattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// gitOriginPattern is a literal https origin (lib/connector-names.nix
// isGitOrigin): scheme and host[:port] only.
var gitOriginPattern = regexp.MustCompile(`^https://[^/?#@\s]+$`)

// connectorKnob is the part of a Connector's own knob the wizard reads.
type connectorKnob struct {
	Env     string `json:"env"`
	Secret  bool   `json:"secret"`
	Default any    `json:"default"`
	Doc     string `json:"doc"`
}

// thirdPartyConnector is a Connector read from a -connector flake's exported
// `connectorData`, validated and reduced to what the wizard offers it by.
type thirdPartyConnector struct {
	// Ref is the flake reference the operator passed.
	Ref string
	// Row is the backend row core derives from the data: its credential
	// variable from the name, its identity, base and Git remote variables from
	// the knob keys the data names (lib/flakeModule.nix).
	Row backendrows.Row
	// Knobs is the Connector's own knobs, by key.
	Knobs map[string]connectorKnob
	// Core is the core knobs its base or gitRemote names, by key: Core resolves
	// those against the whole env schema, so they are not in Knobs.
	Core map[string]coreKnob
}

// connectorProjection is the JSON hostEnvironment.ConnectorData returns: the
// data without its functions (`module`, `driver`, `fragments`), `backend`
// standing for whether `module` is set.
type connectorProjection struct {
	Name        string                   `json:"name"`
	DisplayName string                   `json:"displayName"`
	Axes        []string                 `json:"axes"`
	Backend     bool                     `json:"backend"`
	Routes      []connectorhost.Route    `json:"routes"`
	Scheme      string                   `json:"scheme"`
	Identity    string                   `json:"identity"`
	Base        string                   `json:"base"`
	GitRemote   string                   `json:"gitRemote"`
	Knobs       map[string]connectorKnob `json:"knobs"`
}

// parseThirdPartyConnector validates the projection data of the flake at ref.
func parseThirdPartyConnector(ref string, data []byte) (thirdPartyConnector, error) {
	var p *connectorProjection
	if err := json.Unmarshal(data, &p); err != nil {
		return thirdPartyConnector{}, fmt.Errorf("reading connector data of %s: %w", ref, err)
	}
	if p == nil {
		return thirdPartyConnector{}, fmt.Errorf("%s: %w; a Connector flake exports its row as `connectorData` (see docs/reference.md)", ref, errNoConnectorData)
	}
	name := p.Name
	if !connectorNamePattern.MatchString(name) {
		return thirdPartyConnector{}, fmt.Errorf("%w: %q must match %s", errBadConnectorName, name, connectorNamePattern)
	}
	if slices.Contains(reservedConnectorNames, name) {
		return thirdPartyConnector{}, fmt.Errorf("%w: %s is one of %s; a third-party Connector must take another name", errReservedConnectorName, name, strings.Join(reservedConnectorNames, ", "))
	}
	if _, ok := backend.ByName(name); ok {
		return thirdPartyConnector{}, fmt.Errorf("%w: %s is not the first-party %[2]s Connector; a first-party backend name always means the first-party Connector (ADR 0073), so a third-party Connector must take another name", errFirstPartyConnectorName, name)
	}
	// These fields are single-line text written to harness.env and flake.nix or
	// printed raw in the grant, so a hidden character is refused. Route text is
	// structured and only displayed, so the grant quotes it instead.
	for _, f := range []struct{ field, text string }{{"displayName", p.DisplayName}, {"scheme", p.Scheme}, {"gitRemote", p.GitRemote}} {
		if strings.ContainsFunc(f.text, hiddenRune) {
			return thirdPartyConnector{}, fmt.Errorf("%w: %s's `%s` is one line of plain text", errBadPlainText, name, f.field)
		}
	}
	if !p.Backend {
		return thirdPartyConnector{}, fmt.Errorf("%w: %s sets no `module`, so there is no backend to offer", errNoBackendRow, name)
	}
	if err := checkAxes(name, p.Axes); err != nil {
		return thirdPartyConnector{}, err
	}
	if err := checkKnobs(name, p.Knobs); err != nil {
		return thirdPartyConnector{}, err
	}
	if slices.Contains(p.Axes, axisForge) && p.GitRemote == "" {
		return thirdPartyConnector{}, fmt.Errorf("%w: %s names the \"forge\" axis, so it must declare `gitRemote` (a literal https origin, or the key of the knob holding the forge's https base URL)", errNoGitRemote, name)
	}

	display := p.DisplayName
	if display == "" {
		display = name
	}
	row := backendrows.Row{
		Name:          name,
		Routes:        p.Routes,
		CredentialEnv: backend.ThirdPartySignal(name) + "_TOKEN",
		Axes:          p.Axes,
		DisplayName:   display,
	}
	if p.Scheme != "" && p.Scheme != backendrows.SchemeBearer {
		row.CredentialScheme = p.Scheme
	}
	var err error
	// Core resolves identity against the Connector's own knobs alone
	// (names.backendKnobError), base and a knob-key gitRemote against those, then
	// the whole env schema. Nothing here refuses a Connector knob that shares a
	// core knob's key or env, so the own knob wins the lookup; only Core's fold
	// refuses the collision, at eval time, after the scaffold is written.
	core := map[string]coreKnob{}
	if row.IdentityEnv, err = knobEnv(name, "identity", p.Identity, p.Knobs); err != nil {
		return thirdPartyConnector{}, err
	}
	var hit *coreKnob
	if row.BaseEnv, hit, err = baseKnobEnv(name, "base", p.Base, p.Knobs); err != nil {
		return thirdPartyConnector{}, err
	} else if hit != nil {
		core[p.Base] = *hit
	}
	if gitOriginPattern.MatchString(p.GitRemote) {
		row.GitRemote = p.GitRemote
	} else if row.GitRemoteEnv, hit, err = baseKnobEnv(name, "gitRemote", p.GitRemote, p.Knobs); err != nil {
		return thirdPartyConnector{}, err
	} else if hit != nil {
		core[p.GitRemote] = *hit
	}
	return thirdPartyConnector{Ref: ref, Row: row, Knobs: p.Knobs, Core: core}, nil
}

func checkAxes(name string, axes []string) error {
	if len(axes) == 0 {
		return fmt.Errorf("%w: %s must declare `axes`, a non-empty list drawn from \"tracker\", \"forge\"", errBadAxes, name)
	}
	for i, a := range axes {
		if a != axisTracker && a != axisForge {
			return fmt.Errorf("%w: %s names %q; the axes are \"tracker\", \"forge\"", errBadAxes, name, a)
		}
		if slices.Contains(axes[:i], a) {
			return fmt.Errorf("%w: %s names %q twice; list each axis once", errBadAxes, name, a)
		}
	}
	return nil
}

// checkKnobs refuses a knob that could break out of a harness.env line:
// harness.env is shell-sourced, and the wizard writes each knob's env and
// default into it.
func checkKnobs(name string, knobs map[string]connectorKnob) error {
	for _, key := range slices.Sorted(maps.Keys(knobs)) {
		k := knobs[key]
		if k.Env != "" && !knobEnvPattern.MatchString(k.Env) {
			return fmt.Errorf("%w: %s's knob %q has env %q, which must match %s", errBadKnobEnv, name, key, k.Env, knobEnvPattern)
		}
		if k.Default != nil && strings.ContainsFunc(knobDefault(k.Default), hiddenRune) {
			return fmt.Errorf("%w: %s's knob %q has a default with a control or format character; a default is one line of text", errBadKnobDefault, name, key)
		}
	}
	return nil
}

// knobEnv resolves the knob key a backend field names to the Connector's own
// knob env; "" is a field the data leaves unset.
func knobEnv(name, field, key string, knobs map[string]connectorKnob) (string, error) {
	if key == "" {
		return "", nil
	}
	k, ok := knobs[key]
	if !ok {
		return "", fmt.Errorf("%w: %s's `%s` names %q, which is not in its `knobs`", errUnknownKnobKey, name, field, key)
	}
	if k.Env == "" {
		return "", fmt.Errorf("%w: %s's `%s` knob %q has no `env`", errKnobNoEnv, name, field, key)
	}
	return k.Env, nil
}

// baseKnobEnv is knobEnv for a field Core also resolves against the core env
// schema: the Connector's own knob, else a core knob, which it returns.
func baseKnobEnv(name, field, key string, own map[string]connectorKnob) (string, *coreKnob, error) {
	if _, ok := own[key]; ok || key == "" {
		env, err := knobEnv(name, field, key, own)
		return env, nil, err
	}
	k, ok := coreKnobs[key]
	if !ok {
		return "", nil, fmt.Errorf("%w: %s's `%s` names %q, which is neither one of its `knobs` nor a core knob a Consumer can configure (a flake setting or a secret)", errUnknownKnobKey, name, field, key)
	}
	return k.Env, &k, nil
}

// absoluteFlakeRef makes a relative path flake reference absolute against the
// working directory, which builtins.getFlake requires; any other reference
// passes through.
func absoluteFlakeRef(ref string) (string, error) {
	prefix, path := "", ref
	if rest, ok := strings.CutPrefix(ref, "path:"); ok {
		prefix, path = "path:", rest
	}
	if path != "." && path != ".." && !strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "../") {
		return ref, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return prefix + abs, nil
}

// connectorProjectionNix projects a Connector's `connectorData` to JSON; the
// quickstart-golden check applies the same file to the fixture Connector.
//
//go:embed connector-data-projection.nix
var connectorProjectionNix string

// connectorDataExpr evaluates to the projection, or null for a flake with no
// `connectorData`. The ref arrives through the environment, never spliced in.
var connectorDataExpr = `let flake = builtins.getFlake (builtins.getEnv "SPINDRIFT_CONNECTOR_REF"); in
if flake ? connectorData then (` + connectorProjectionNix + `) flake.connectorData else null`

// readThirdPartyConnector reads and validates the Connector flake at ref; an
// empty ref is no -connector flag and returns nil.
func readThirdPartyConnector(env Environment, ref string) (*thirdPartyConnector, error) {
	if ref == "" {
		return nil, nil
	}
	data, err := env.ConnectorData(ref)
	if err != nil {
		return nil, err
	}
	c, err := parseThirdPartyConnector(ref, data)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// strategy is the generic Connector backend for c's row, with an
// AcquireToken that collects the derived credential. It carries no probe:
// quickstart has no Connector sandbox, so `spindrift doctor` checks the
// credential.
func (c *thirdPartyConnector) strategy() backendkit.Strategy {
	s := backendkit.Connector(c.Row)
	env := c.Row.CredentialEnv
	s.AcquireToken = func(_ backendkit.Shared, _ backendkit.Lookup, p backendkit.TokenPrompt) (string, error) {
		if v := p.Getenv(env); v != "" {
			fmt.Fprintf(p.Out, "reusing ambient %s\n", env)
			return v, nil
		}
		token := p.PromptMasked(fmt.Sprintf("%s credential (%s)", c.Row.DisplayName, env))
		if token == "" {
			return "", fmt.Errorf("no %s provided — rerun `%s` and paste one when prompted", env, p.RerunCmd)
		}
		return token, nil
	}
	return s
}

// choice resolves the Consumer facts of c chosen as backend row: the flake
// input and connectorData that import it, and a harness.env group of its
// credential, then its other knobs by env. A knob with a default is written
// commented out, so the default still applies. The Connector's own knobs are
// host env knobs, so the flake settings block has no entry for them; a core
// secret its base or gitRemote names joins harness.env, and a core settings
// knob goes to the flake settings block at its path, as harness.env may not
// set it (inputdoc.AmbientKnobError).
func (c *thirdPartyConnector) choice(row backendkit.Strategy) backendChoice {
	name, env := c.Row.Name, c.Row.CredentialEnv
	stanza := consumerStanza{
		DisplayName:   c.Row.DisplayName,
		Secrets:       []stanzaSecret{{Env: env, Secret: true}},
		Credential:    env,
		FlakeInput:    fmt.Sprintf("%s = {\n  url = \"%s\";\n  inputs.core.follows = \"spindrift\";\n};\n", name, nixEscape(c.Ref)),
		ConnectorData: "inputs." + name + ".connectorData",
	}
	defaults := map[string]string{}
	for _, k := range slices.SortedFunc(maps.Values(c.Knobs), func(a, b connectorKnob) int { return strings.Compare(a.Env, b.Env) }) {
		switch {
		case k.Env == "" || k.Env == env:
		case k.Secret:
			stanza.Secrets = append(stanza.Secrets, stanzaSecret{Env: k.Env, Secret: true})
		case k.Default == nil:
			stanza.Secrets = append(stanza.Secrets, stanzaSecret{Env: k.Env})
		default:
			defaults[k.Env] = knobDefault(k.Default)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(c.Core)) {
		k := c.Core[key]
		switch {
		case k.Secret:
			if k.Env != env {
				stanza.Secrets = append(stanza.Secrets, stanzaSecret{Env: k.Env, Secret: true})
			}
		default:
			stanza.Settings = append(stanza.Settings, stanzaSetting{Env: k.Env, Path: k.Path, Default: k.Default, Axes: c.Row.Axes})
		}
	}
	return backendChoice{name: name, row: row, stanza: stanza, tokenEnv: env, defaults: defaults}
}

// knobDefault is a knob's default as harness.env spells it.
func knobDefault(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// grantText is the Connector's whole grant as the operator reviews it before
// accepting it into the Route baseline: the parts the baseline records, plus
// the identity variable.
func (c *thirdPartyConnector) grantText() string {
	r := c.Row
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s (%s) is a third-party Connector and runs only within the grant below, from %s:\n", r.DisplayName, r.Name, c.Ref)
	b.WriteString("  Routes:\n")
	for _, route := range r.Routes {
		// A Connector-authored path may carry escapes that hide the Route
		// beneath it on a terminal while the baseline still records it.
		text := route.String()
		if strings.ContainsFunc(text, hiddenRune) {
			text = strconv.Quote(text)
		}
		fmt.Fprintf(&b, "    %s\n", text)
	}
	fmt.Fprintf(&b, "  Credential: %s (%s)\n", r.CredentialEnv, r.Scheme())
	for _, kv := range []struct{ label, val string }{
		{"Identity variable", r.IdentityEnv},
		{"Base URL variable", r.BaseEnv},
		{"Git remote", r.GitRemote},
	} {
		if kv.val != "" {
			fmt.Fprintf(&b, "  %s: %s\n", kv.label, kv.val)
		}
	}
	if r.GitRemoteEnv != "" {
		fmt.Fprintf(&b, "  Git remote: env %s\n", r.GitRemoteEnv)
	}
	fmt.Fprintf(&b, "  Axes: %s\n", strings.Join(r.Axes, ", "))
	return b.String()
}

// writeBaseline records the Connector's grant in dir's Route baseline file,
// leaving every other Connector's entry as it was. A file it cannot merge into
// stays untouched.
func (c *thirdPartyConnector) writeBaseline(dir string) error {
	path := filepath.Join(dir, backendrows.BaselineFile)
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := backendrows.MergeBaseline(existing, c.Row)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}
