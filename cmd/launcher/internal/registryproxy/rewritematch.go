package registryproxy

import "spindrift.dev/launcher/internal/registryvocab"

// findResponseRewriteRow returns the first row matching method and path, with
// the base it matched under. A row matches only against the bases derived for
// its own ecosystem (ADR 0047), never by stripping a suffix off path or
// guessing from media type.
func findResponseRewriteRow(method, path string, rs routeState, rows []registryvocab.RewriteRow) (*registryvocab.RewriteRow, string) {
	for i := range rows {
		row := &rows[i]
		if row.Method != method {
			continue
		}
		for _, base := range rs.basesByEcosystem[row.Ecosystem] {
			if row.Matches(path, base) {
				return row, base
			}
		}
	}
	return nil, ""
}
