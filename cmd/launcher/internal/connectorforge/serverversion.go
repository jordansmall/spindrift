package connectorforge

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorwire"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
)

// maxVersionLen bounds the version string, which core prints.
const maxVersionLen = 64

// ErrNoServerVersion marks a Connector that does not declare
// "forge.serverVersion": its server's version is unknown, which is not an old
// server.
var ErrNoServerVersion = errors.New("connector does not declare forge.serverVersion")

// ServerVersion asks c for the version of the forge server t names. It returns
// ErrNoServerVersion when c does not declare "forge.serverVersion".
func ServerVersion(c *connectorhost.Connector, t Target) (forge.ServerVersion, error) {
	return serverVersion(newPushOnly(c.Call, c.Capabilities, c, t, retry.Clock{}).call, c.Capabilities, t)
}

func serverVersion(call guestCall, caps []string, t Target) (forge.ServerVersion, error) {
	if !slices.Contains(caps, capServerVersion) {
		return forge.ServerVersion{}, ErrNoServerVersion
	}
	var res wireServerVersion
	p := struct {
		Target Target `json:"target"`
	}{t}
	if err := call(context.Background(), "forge.serverVersion", p, &res); err != nil {
		return forge.ServerVersion{}, err
	}
	return forge.ServerVersion(res), nil
}

func checkServerVersion(v wireServerVersion) error {
	switch {
	case v.Version == "":
		return fmt.Errorf("%w: forge.serverVersion named no version", ErrAnswer)
	case len(v.Version) > maxVersionLen:
		return fmt.Errorf("%w: forge.serverVersion version is %d bytes, over %d", ErrAnswer, len(v.Version), maxVersionLen)
	case !connectorwire.CleanText(v.Version):
		return fmt.Errorf("%w: forge.serverVersion version holds a control character", ErrAnswer)
	case v.Major < 0:
		return fmt.Errorf("%w: forge.serverVersion major %d is negative", ErrAnswer, v.Major)
	}
	return nil
}
