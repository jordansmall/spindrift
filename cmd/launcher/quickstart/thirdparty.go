package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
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
	errUnknownKnobKey          = errors.New("backend field does not name one of the Connector's own knobs")
)

// connectorNamePattern is what the name becomes: a Nix attribute name
// (`inputs.<name>`) and the stem core upper-cases into the axis signal and
// credential variable (backend.ThirdPartySignal), so lowercase, digits and `-`.
var connectorNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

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
	// Knobs is the Connector's own knobs by key.
	Knobs map[string]connectorKnob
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
	if _, ok := backend.ByName(name); ok {
		return thirdPartyConnector{}, fmt.Errorf("%w: %s is not the first-party %[2]s Connector; a first-party backend name always means the first-party Connector (ADR 0073), so a third-party Connector must take another name", errFirstPartyConnectorName, name)
	}
	if !p.Backend {
		return thirdPartyConnector{}, fmt.Errorf("%w: %s sets no `module`, so there is no backend to offer", errNoBackendRow, name)
	}
	if err := checkAxes(name, p.Axes); err != nil {
		return thirdPartyConnector{}, err
	}

	row := backendrows.Row{
		Name:          name,
		Routes:        p.Routes,
		CredentialEnv: backend.ThirdPartySignal(name) + "_TOKEN",
		Axes:          p.Axes,
		DisplayName:   p.DisplayName,
	}
	if p.Scheme != "" && p.Scheme != backendrows.SchemeBearer {
		row.CredentialScheme = p.Scheme
	}
	var err error
	if row.IdentityEnv, err = knobEnv(name, "identity", p.Identity, p.Knobs); err != nil {
		return thirdPartyConnector{}, err
	}
	if row.BaseEnv, err = knobEnv(name, "base", p.Base, p.Knobs); err != nil {
		return thirdPartyConnector{}, err
	}
	if gitOriginPattern.MatchString(p.GitRemote) {
		row.GitRemote = p.GitRemote
	} else if row.GitRemoteEnv, err = knobEnv(name, "gitRemote", p.GitRemote, p.Knobs); err != nil {
		return thirdPartyConnector{}, err
	}
	return thirdPartyConnector{Ref: ref, Row: row, Knobs: p.Knobs}, nil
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
		return "", fmt.Errorf("%w: %s's `%s` knob %q has no `env`", errUnknownKnobKey, name, field, key)
	}
	return k.Env, nil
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

// connectorDataExpr evaluates to the projection, or null for a flake with no
// `connectorData`. The ref arrives through the environment, never spliced in.
const connectorDataExpr = `
let
  flake = builtins.getFlake (builtins.getEnv "SPINDRIFT_CONNECTOR_REF");
  d = flake.connectorData;
  knob = k: {
    env = k.env or "";
    secret = k.secret or false;
    default = k.default or null;
    doc = k.doc or "";
  };
in
if !(flake ? connectorData) then null else {
  name = d.name;
  displayName = d.displayName or "";
  axes = d.axes or [ ];
  backend = d ? module;
  routes = d.routes or [ ];
  scheme = d.scheme or "bearer";
  identity = d.identity or "";
  base = d.base or "";
  gitRemote = d.gitRemote or "";
  knobs = builtins.mapAttrs (_: knob) (d.knobs or { });
}
`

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
