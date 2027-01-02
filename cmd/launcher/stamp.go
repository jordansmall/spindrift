package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"

	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/inputdoc"
)

// dispatchStamp is the deployment facts every Pass log's dispatch_start
// carries. Knobs holds every non-secret schema knob with URL userinfo stripped;
// the explicit inputdoc.SecretKnobs skip holds even if the generator changes.
func dispatchStamp(reviewModel string) hostop.DispatchStart {
	secret := make(map[string]bool, len(inputdoc.SecretKnobs))
	for _, s := range inputdoc.SecretKnobs {
		secret[s.Env] = true
	}
	knobs := make(map[string]string, len(inputdoc.SchemaFlags))
	for _, e := range inputdoc.SchemaFlags {
		if !secret[e.Env] {
			knobs[e.Env] = redactUserinfo(resolvedKnob(e.Env))
		}
	}
	return hostop.DispatchStart{
		Revision:      revision,
		RoleModels:    stampRoleModels(reviewModel),
		DriverVersion: docArtifacts().Shared.DriverVersion.String(),
		Knobs:         knobs,
	}
}

// redactUserinfo strips a URL's userinfo entirely: Redacted() keeps a bare
// username, and in https://<token>@host that username is the credential, while
// .spindrift/logs/ is uploaded as an Actions artifact.
func redactUserinfo(v string) string {
	if u, err := url.Parse(v); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	return v
}

// stampRoleModels overlays the baked roster (ROLE_MODELS) with the two runtime
// switches: the effective MODEL knob, and reviewModel for the reviewer,
// mirroring ReviewModelOverride.
func stampRoleModels(reviewModel string) map[string]string {
	models := map[string]string{}
	if raw := docArtifacts().Shared.RoleModels.String(); raw != "" {
		if err := json.Unmarshal([]byte(raw), &models); err != nil || models == nil {
			if err != nil {
				fmt.Fprintf(os.Stderr, "==> ROLE_MODELS artifact is not valid JSON (%v) -- dispatch_start omits the baked roster\n", err)
			}
			models = map[string]string{}
		}
	}
	if m := resolvedKnob("MODEL"); m != "" {
		models["main"] = m
	}
	if reviewModel != "" {
		models["reviewer"] = reviewModel
	}
	return models
}
