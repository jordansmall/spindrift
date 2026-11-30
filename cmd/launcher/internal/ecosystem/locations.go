package ecosystem

import "strings"

// ConfigLocations says where in the Target repo each discoverable Strategy's
// config is read, grouped by reach: root-only spellings at the repo root,
// NestedConfigs spellings in any directory. A Strategy is discoverable when it
// has config paths and a ConfigParser, the filter registrydiscover.Extract
// applies. Error advice and the generated docs share it so they cannot drift.
func ConfigLocations(rows []Strategy) string {
	var rooted, nested []string
	for _, row := range rows {
		paths := row.ConfigPaths()
		if len(paths) == 0 || row.ConfigParser == nil {
			continue
		}
		spellings := "`" + strings.Join(paths, "` or `") + "`"
		if row.NestedConfigs {
			nested = append(nested, spellings)
		} else {
			rooted = append(rooted, spellings)
		}
	}
	var parts []string
	if len(rooted) > 0 {
		parts = append(parts, strings.Join(rooted, ", ")+" at the repo root")
	}
	if len(nested) > 0 {
		parts = append(parts, strings.Join(nested, ", ")+" in any directory")
	}
	return strings.Join(parts, " and ")
}
