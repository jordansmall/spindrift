package oci

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"spindrift.dev/launcher/internal/runner"
)

// trustBundleProbeArgs assembles the run args for a throwaway container that
// binds probeFile at runner.TrustBundleTarget and prints the image's roots
// followed by it. Built from runArgs like a real Box, so the hardening and
// network match; only Intercept's flags are left off, since they say nothing
// about the mount.
func (a *ociAdapter) trustBundleProbeArgs(probeFile, containerName string) []string {
	full := a.runArgs(runner.Box{Name: containerName}, probeFile)
	args := append([]string{full[0], "--rm", "--entrypoint", "cat"}, probeArgsFromRunArgs(full)...)
	return append(args, a.boxImg.tag, runner.ImageRootsPath, runner.TrustBundleTarget)
}

// imageRoots reads the Box image's public roots through a throwaway container
// that mounts a probe file where the real bundle will go, so a runtime that
// rejects that mount (Rancher Desktop has rejected host temp dirs before) fails
// the launch here, before the Box starts. The probe file sits in a dir made the
// way the bundle's is. Roots are cached per image after a success only; a
// failure is never cached.
func (a *ociAdapter) imageRoots() ([]byte, error) {
	// Held across the probe so concurrent launches share one probe.
	a.roots.mu.Lock()
	defer a.roots.mu.Unlock()
	if roots, ok := a.roots.byImage[a.boxImg.tag]; ok {
		return roots, nil
	}
	roots, err := a.probeImageRoots()
	if err != nil {
		return nil, err
	}
	if a.roots.byImage == nil {
		a.roots.byImage = map[string][]byte{}
	}
	a.roots.byImage[a.boxImg.tag] = roots
	return roots, nil
}

type rootsCache struct {
	mu      sync.Mutex
	byImage map[string][]byte
}

// trustBundleProbeTimeout bounds the throwaway container that reads the roots.
const trustBundleProbeTimeout = 30 * time.Second

func (a *ociAdapter) probeImageRoots() ([]byte, error) {
	dir, err := socketBaseTempDir("spindrift-trust-probe-*", "trust bundle probe dir")
	if err != nil {
		return nil, fmt.Errorf("intercept: trust bundle probe: %w", err)
	}
	defer os.RemoveAll(dir)
	// Unique, so a Box image that prints something else at the target, or a
	// mount that shows the container a stale or empty file, cannot pass.
	// It doubles as the probe container's name.
	marker := fmt.Sprintf("spindrift-trust-probe-%d-%d", os.Getpid(), time.Now().UnixNano())
	probeFile := filepath.Join(dir, runner.TrustBundleFile)
	if err := os.WriteFile(probeFile, []byte(marker), 0o644); err != nil {
		return nil, fmt.Errorf("intercept: trust bundle probe: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), trustBundleProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.cli, a.trustBundleProbeArgs(probeFile, marker)...)
	cmd.WaitDelay = cliWaitDelay
	// Stdout alone is compared against the marker: a runtime's stderr warnings
	// on a good run must not read as a missing marker.
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("intercept: trust bundle probe: %s timed out after %s mounting %s into a throwaway container: %s", a.cli, trustBundleProbeTimeout, probeFile, stderr.String())
		}
		return nil, fmt.Errorf("intercept: trust bundle probe: %s rejected the trust bundle mount of %s at %s, or the image has no roots at %s: %w: %s", a.cli, probeFile, runner.TrustBundleTarget, runner.ImageRootsPath, err, stderr.String())
	}
	roots, ok := bytes.CutSuffix(stdout.Bytes(), []byte(marker))
	if !ok {
		return nil, fmt.Errorf("intercept: trust bundle probe: %s started the container but the trust bundle mounted at %s was not visible in it", a.cli, runner.TrustBundleTarget)
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("intercept: trust bundle probe: %s found an empty %s in image %s, so the Box trust bundle would drop every public root", a.cli, runner.ImageRootsPath, a.boxImg.tag)
	}
	return roots, nil
}

// writeTrustBundle composes the image roots and the Box CA certificate into a
// fresh dir and returns the file's path plus the dir to remove. The dir is made
// like the probe's.
func (a *ociAdapter) writeTrustBundle(box runner.Box) (file, dir string, err error) {
	roots, err := a.imageRoots()
	if err != nil {
		return "", "", err
	}
	dir, err = socketBaseTempDir("spindrift-trust-*", "trust bundle dir")
	if err != nil {
		return "", "", fmt.Errorf("intercept: trust bundle: %w", err)
	}
	file = filepath.Join(dir, runner.TrustBundleFile)
	if err := os.WriteFile(file, runner.TrustBundle(roots, box.Intercept.BoxCACert), 0o644); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", fmt.Errorf("intercept: trust bundle: %w", err)
	}
	return file, dir, nil
}
