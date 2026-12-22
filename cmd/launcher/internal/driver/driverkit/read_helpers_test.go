package driverkit

import "spindrift.dev/launcher/internal/usage"

// Path-taking forms of the unexported (*Log) readers, so a test names the
// log file and decoder instead of decoding by hand.

func lastMessageTextAt(path string, nd func() Decoder) (string, error) {
	l, err := DecodeLog(path, nd)
	if err != nil {
		return "", err
	}
	return l.lastMessageText(), nil
}

func resultTextAt(path string, nd func() Decoder) (string, error) {
	l, err := DecodeLog(path, nd)
	if err != nil {
		return "", err
	}
	return l.resultText(), nil
}

func baselinesAfterAt(path string, nd func() Decoder, base SessionBaselines) (SessionBaselines, error) {
	l, err := DecodeLog(path, nd)
	if err != nil {
		return nil, err
	}
	return l.baselinesAfter(base), nil
}

func usageByModelAt(path string, nd func() Decoder, family ModelFamily, src TotalsSource) ([]usage.ModelUsage, error) {
	l, err := DecodeLog(path, nd)
	if err != nil {
		return nil, err
	}
	return l.usageByModel(family, src), nil
}

func usageByAgentAt(path string, nd func() Decoder, src TotalsSource) ([]usage.AgentUsage, error) {
	l, err := DecodeLog(path, nd)
	if err != nil {
		return nil, err
	}
	return l.usageByAgent(src), nil
}

// extractUsageAt takes its own byModel and byAgent so a test can fail one
// breakdown (issue #674).
func extractUsageAt(
	path string,
	nd func() Decoder,
	src TotalsSource,
	byModel func(path string) ([]usage.ModelUsage, error),
	byAgent func(path string) ([]usage.AgentUsage, error),
) (usage.Report, error) {
	l, err := DecodeLog(path, nd)
	if err != nil {
		return usage.Report{}, err
	}
	return l.extractUsage(src,
		func() ([]usage.ModelUsage, error) { return byModel(path) },
		func() ([]usage.AgentUsage, error) { return byAgent(path) },
	), nil
}
