package registryvocab

import (
	"fmt"
	"strings"
)

// Binding is how a Box's package managers are pointed at the registry proxy
// (ADR 0079): Config Binding rewrites their config, Intercept Binding leaves
// it alone and intercepts the traffic.
type Binding string

const (
	// BindingConfig rewrites each package manager's config to name the proxy.
	BindingConfig Binding = "config"
	// BindingIntercept leaves package manager config alone and intercepts the
	// traffic.
	BindingIntercept Binding = "intercept"
)

var bindings = []Binding{BindingConfig, BindingIntercept}

// ParseBinding returns the Binding named s, or an error listing the valid
// values. It rejects "": callers map an absent setting through OrDefault.
func ParseBinding(s string) (Binding, error) {
	for _, b := range bindings {
		if string(b) == s {
			return b, nil
		}
	}
	quoted := make([]string, len(bindings))
	for i, b := range bindings {
		quoted[i] = fmt.Sprintf("%q", string(b))
	}
	return "", fmt.Errorf("binding %q is not one of %s", s, strings.Join(quoted, ", "))
}

// OrDefault returns BindingConfig for the zero Binding and b otherwise.
func (b Binding) OrDefault() Binding {
	if b == "" {
		return BindingConfig
	}
	return b
}

// RoutePathSet is a routes file's path-set key (ADR 0079): whether an
// Ecosystem Strategy derives a route's enforced path-set from the Target repo's
// committed config, or the route's allow declares it whole.
type RoutePathSet string

const (
	// RoutePathSetDerived is the default: a Strategy derives the path-set.
	RoutePathSetDerived RoutePathSet = "derived"
	// RoutePathSetDeclared makes the route's allow prefixes the whole path-set.
	RoutePathSetDeclared RoutePathSet = "declared"
)
