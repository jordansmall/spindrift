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
// re-resolved. Minters like `gcloud auth print-access-token` return a cached
// token that may have only minutes left, so refresh often.
const piModelsTokenRefresh = 5 * time.Minute

// piModelsTokenRetry is the wait after a failed refresh and the floor between
// successive failed attempts. It is fixed, with no backoff: a caching minter's
// token may have only minutes left, so a quick retry lands before it expires.
const piModelsTokenRetry = time.Minute

// credentialRunPrefix names the per-process dirs (and their run-*.lock files)
// under the credential root.
const credentialRunPrefix = "run-"

// piModelsTokenFile is the file name inside the mounted credentials dir.
const piModelsTokenFile = "pi-models-token"

// startPiModelsToken keeps value current in a per-process dir that every Box
// mounts at /credentials. The dir is 0755 inside a 0700 root: rootless podman
// remaps the Box uid and needs o+rx, while the root keeps other host users
// out. A SIGKILLed launcher's leftover is reaped by sweepOrphanedLockedDirs.
func startPiModelsToken(pwd, value, cmd string, every, retry time.Duration, stderr io.Writer) (dir string, release func(), err error) {
	const env = "PI_MODELS_TOKEN"
	root := hostpaths.CredentialRoot(pwd)
	if value == "" {
		return "", func() {}, nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, err
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", nil, err
	}
	lock, dir, err := lockeddir.Create(root, credentialRunPrefix)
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
