# Code scanning alerts needing a decision

Each section's anchor is its alert id; a finding about an alert must cite that id.

## Alert 4

- needs a decision: a new alert, with no Fix PR to wait for
- severity: critical
- tool: CodeQL
- rule: go/sql-injection
- path: internal/db/query.go
- line: 42
- message: This query depends on a user-provided value.

## Alert 9

- needs a decision: its finding was closed while the alert stayed open
- severity: medium
- tool: CodeQL
- rule: js/xss
- path: web/src/render.js
- line: 120
- message: Cross-site scripting vulnerability due to a user-provided value.

## Alert 21

- needs a decision: a new alert, with no Fix PR to wait for
- severity: none
- tool: Semgrep OSS
- rule: py/clear-text-logging-sensitive-data
- path: app/log.py
- line: 7
- message: none
