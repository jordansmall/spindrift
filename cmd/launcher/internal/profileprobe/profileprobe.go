// Package profileprobe fills a silent registry probe's auth scheme from the
// matching Host profile. It is its own package so the profile table stays out
// of route resolution's import closure (ADR 0071).
package profileprobe

import (
	"spindrift.dev/launcher/internal/hostprofile"
	"spindrift.dev/launcher/internal/registrydiscover"
)

// Fill wraps probe so a response with no usable challenge takes its scheme
// from the matching Host profile. A scheme the registry announced always wins
// (ADR 0071 decision 2).
func Fill(probe registrydiscover.Probe) registrydiscover.Probe {
	return func(upstreamBaseURL string) registrydiscover.ProbeResult {
		res := probe(upstreamBaseURL)
		row, ok := hostprofile.Match(upstreamBaseURL, res.Header)
		if !ok {
			return res
		}
		res.Profile = registrydiscover.ProfileAdvice{
			Name:             row.Name,
			Note:             row.Note,
			BasicUsername:    row.BasicUsername,
			BareTokenScheme:  row.BareTokenScheme,
			CredentialHelper: row.CredentialHelper,
			Siblings:         row.Siblings,
		}
		if res.Scheme == "" && row.AuthScheme != "" {
			res.Scheme, res.SchemeFromProfile = row.AuthScheme, true
		}
		return res
	}
}
