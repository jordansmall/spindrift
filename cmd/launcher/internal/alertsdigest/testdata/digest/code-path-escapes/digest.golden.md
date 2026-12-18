# Code scanning alerts needing a decision

Each section's anchor is its alert id; a finding about an alert must cite that id.

## Alert 3

- needs a decision: no Fix PR past the grace period
- severity: high
- tool: CodeQL
- rule: go/path-injection
- path: pkg/util/file.go
- line: 15
- message: Inside the repo.
