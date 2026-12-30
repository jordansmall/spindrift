package main

const testReconcilePR = "https://github.com/owner/repo/pull/77"

func reconcileConfig() config {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	c.MaxFixAttempts = 3
	c.Label = "ready-for-agent"
	return c
}
