# Dependency alerts needing a decision

Each section's anchor is its alert id; a finding about an alert must cite that id.

## Alert 44

- needs a decision: its Fix PR's checks are failing
- severity: high
- ecosystem: pip
- package: django
- manifest: api/requirements.txt
- vulnerable range: >= 4.2, < 4.2.10
- patched version: 4.2.10
- advisory: CVE-2024-24680
- weaknesses: CWE-400
- fix PR: #88 (checks failing)
