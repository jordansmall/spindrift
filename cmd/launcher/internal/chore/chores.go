package chore

import "errors"

// ErrNoChores is the "BUTLER_CHORES names no Chore" condition the daemon's
// butler gate and butlerPreflight share; each caller wraps it with its own
// prefix.
var ErrNoChores = errors.New("no chores enabled (BUTLER_CHORES is empty)")

// ErrNoSources is ErrNoChores for the Security kind: SECURITY_SOURCES lists no
// source.
var ErrNoSources = errors.New("no Security sources enabled (SECURITY_SOURCES is empty)")
