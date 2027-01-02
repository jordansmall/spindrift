package driver

import (
	"strings"
)

// HostLine reports whether line is a host-written spindrift_op line, and the
// role a pass_start op starts. The host passes these lines to a Decoder so its
// state can follow passes, and discards the Decoder's output for them.
func HostLine(line string) (passRole string, ok bool) {
	v, ok := Scan(strings.TrimSpace(line))
	if !ok {
		return "", false
	}
	return HostLineOf(v)
}

// HostLineOf is HostLine for a line already scanned. It reads the root as
// encoding/json would a struct, repeated keys and mistyped fields included.
func HostLineOf(v Value) (passRole string, ok bool) {
	if v.Kind() != Object { // null decodes to the zero struct, which is no host line
		return "", false
	}
	var typ, op, role string
	var hasOp bool
	for k, m := range v.Members() {
		switch {
		case KeyMatches(k, "type"):
			if !m.DecodeString(&typ) {
				return "", false
			}
		case KeyMatches(k, hostLineType):
			switch m.Kind() {
			case Null:
				hasOp, op, role = false, "", ""
			case Object:
				hasOp = true
				for pk, pv := range m.Members() {
					switch {
					case KeyMatches(pk, "op"):
						if !pv.DecodeString(&op) {
							return "", false
						}
					case KeyMatches(pk, "role"):
						if !pv.DecodeString(&role) {
							return "", false
						}
					}
				}
			default:
				return "", false
			}
		}
	}
	if typ != hostLineType || !hasOp {
		return "", false
	}
	if op != hostLineOpPassStart {
		return "", true
	}
	return passRoles[role], true
}
