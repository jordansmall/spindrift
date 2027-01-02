package main

import "strings"

// exportStartEnv puts the values the shell preambles hold unexported into
// box's own environment, so the orchestrator and the Driver inherit them.
func (r *boxRun) exportStartEnv() error {
	set := func(k, v string) error {
		if err := r.d.Setenv(k, v); err != nil {
			return phaseErr("env-export", err)
		}
		return nil
	}
	if err := set("BRANCH", r.env.Branch); err != nil {
		return err
	}
	for k, v := range map[string]string{
		"DEV_SHELL_NAME":          r.in.DevShellName,
		"DEV_SHELL_PROBE_TIMEOUT": r.in.DevShellProbeTimeout,
	} {
		if v == "" {
			continue
		}
		if err := set(k, v); err != nil {
			return err
		}
	}
	return r.exportDriverBashTimeout(set)
}

// exportDriverBashTimeout exports the Consumer's Bash-timeout knob under each
// env var name the Driver's registry entry lists. A value that is not a
// positive integer is skipped: Claude Code may silently fall back to its cap.
func (r *boxRun) exportDriverBashTimeout(set func(k, v string) error) error {
	ms := r.in.DriverBashTimeoutMS
	if ms == "" {
		return nil
	}
	if strings.HasPrefix(ms, "0") || strings.ContainsFunc(ms, func(c rune) bool { return c < '0' || c > '9' }) {
		r.say("==> WARNING: DRIVER_BASH_TIMEOUT_MS='%s' is not a positive integer (milliseconds) — leaving the Driver's own Bash timeout", ms)
		return nil
	}
	for _, name := range strings.Fields(r.in.DriverBashTimeoutEnv) {
		if err := set(name, ms); err != nil {
			return err
		}
	}
	return nil
}

// applyDriverEnvMerges folds each env var the Driver's registry entry names
// into its baked JSON config, adding to the Driver's static pins rather than
// replacing them. A malformed knob fails the run before the Driver starts.
func (r *boxRun) applyDriverEnvMerges(driverName string) error {
	for _, m := range r.in.Assembly.Drivers.EnvMergesFor(driverName) {
		content := r.d.Getenv(m.Env)
		if strings.TrimSpace(content) == "" {
			continue
		}
		merged, err := m.Apply(r.d.Getenv(m.Into), content)
		if err != nil {
			return phaseErr("env-merge", err)
		}
		if err := r.d.Setenv(m.Into, merged); err != nil {
			return phaseErr("env-merge", err)
		}
	}
	return nil
}
