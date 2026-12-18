# Dependency alerts needing a decision

Each section's anchor is its alert id; a finding about an alert must cite that id.

## Alert 3

- needs a decision: its Fix PR's checks are failing
- severity: critical
- ecosystem: npm
- package: @scope/left-pad
- manifest: web/package.json
- vulnerable range: >= 1.0.0, < 1.2.3
- patched version: 1.2.3
- advisory: GHSA-2345-6789-cfgh
- weaknesses: CWE-79, CWE-1321
- fix PR: #34 (checks failing)

## Alert 11

- needs a decision: its recorded Fix PR is gone while the alert is open
- severity: high
- ecosystem: go
- package: golang.org/x/net
- manifest: go.mod
- vulnerable range: < 0.17.0
- patched version: 0.17.0
- advisory: CVE-2023-44487
- weaknesses: none

## Alert 7

- needs a decision: no Fix PR past the grace period
- severity: medium
- ecosystem: pip
- package: requests
- manifest: backend/requirements.txt
- vulnerable range: < 2.31.0
- patched version: 2.31.0
- advisory: GHSA-cfgh-2345-mpqr
- weaknesses: CWE-200

## Alert 5

- needs a decision: its finding was closed while the alert stayed open
- severity: low
- ecosystem: cargo
- package: regex
- manifest: Cargo.toml
- vulnerable range: >= 1.5.0, < 1.5.5
- patched version: 1.5.5
- advisory: GHSA-jmpq-rvwx-2345
- weaknesses: none
- fix PR: #9 (checks passing)
