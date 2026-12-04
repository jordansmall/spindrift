package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/lockeddir"
	"spindrift.dev/launcher/internal/tokenfile"
)

// piModelsTokenRefresh is how often a `_CMD`-sourced PI_MODELS_TOKEN is
// re-resolved: the token lives 60 minutes, same reasoning as
// connectorCredentialRefresh.
const piModelsTokenRefresh = 30 * time.Minute

// piModelsTokenRetry is the wait after a failed refresh and the floor between
// successive failed attempts (fixed, no backoff): a failure at minute 30
// retries at about 35, 40, ... 55 (each wait runs from the end of the previous
// attempt), so the last attempt still lands before a 60-minute token expires.
const piModelsTokenRetry = 5 * time.Minute

// runPrefix names the per-process dirs (and their run-*.lock files) under the
// credential root.
const runPrefix = "run-"

// piModelsTokenFile is the file name inside the mounted credentials dir.
const piModelsTokenFile = "pi-models-token"

// startPiModelsToken keeps value (PI_MODELS_TOKEN, refreshed by cmd when set)
// current in a per-process dir under pwd's .spindrift/credentials, which every
// Box mounts at /credentials. With no value it creates nothing and returns an
// empty dir. The returned release stops the refresher and removes the dir; it
// is always safe to call.
//
// The dir is per process so concurrent daemon children in one pwd do not
// collide. It is 0755 inside a 0700 root: rootless podman remaps the Box uid
// and needs o+rx, while the root keeps other host users out.
//
// A SIGKILLed launcher skips release and leaves its token on disk, so every
// start first sweeps stale run dirs. Each dir this launcher creates has a
// flock'd run-*.lock beside it (not inside: the dir is the Box's /credentials),
// held for the run's life; a held lock marks a live sibling whose dir must
// survive. A flock failure other than contention (e.g. ENOLCK on a filesystem
// without lock support) fails the launch when a token is set.
func startPiModelsToken(pwd, value, cmd string, every, retry time.Duration, stderr io.Writer) (dir string, release func(), err error) {
	const env = "PI_MODELS_TOKEN"
	root := hostpaths.CredentialRoot(pwd)
	if value == "" {
		lockeddir.Sweep(root, runPrefix, "credentials dir", stderr)
		return "", func() {}, nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, err
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", nil, err
	}
	lockeddir.Sweep(root, runPrefix, "credentials dir", stderr)
	lock, dir, err := lockeddir.Create(root, runPrefix)
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		lockeddir.Release(lock, dir)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		cleanup()
		return "", nil, err
	}
	stop, err := tokenfile.Start(tokenfile.Options{
		Dir:   dir,
		Name:  piModelsTokenFile,
		Value: value,
		Env:   env,
		Cmd:   cmd,
		Run:   secretCmdRunner,
		Every: every,
		Retry: retry,
		OnRefreshError: func(err error) {
			fmt.Fprintf(stderr, "warning: refreshing %s failed, keeping the last value: %v\n", env, err)
		},
	})
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, func() {
		stop()
		cleanup()
	}, nil
}
