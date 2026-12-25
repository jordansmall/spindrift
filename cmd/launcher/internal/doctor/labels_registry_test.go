package doctor

import (
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatchkind"
)

const unregisteredName = "agent-unregistered-label"

// surfaces holds the three label sources the harness writes from, so a test
// overrides only the one it doctors.
type surfaces struct {
	advisory []string
	kinds    []*dispatchkind.Descriptor
	chores   []chore.Row
}

func defaultSurfaces() surfaces {
	return surfaces{AdvisoryLabelNames(), dispatchkind.All, chore.Rows()}
}

// dedupe drops empty names and repeats, so a label shared by several rows
// reports once.
func dedupe(names []string) []string {
	names = slices.DeleteFunc(names, func(n string) bool { return n == "" })
	slices.Sort(names)
	return slices.Compact(names)
}

// labelViolations collects the labels each surface writes and reports every
// surface that yields none and every name LabelMetaFor does not resolve. It
// takes its inputs so a test can drop one surface's labels and watch the guard
// fail; an empty surface is a violation because a loop that stopped feeding the
// collector would otherwise leave the others green.
func labelViolations(in surfaces) []string {
	var kindLabels, choreLabels []string
	for _, d := range in.kinds {
		kindLabels = append(kindLabels, d.FindingLabel, d.PatchLabel, d.TriggerLabel)
	}
	for _, r := range in.chores {
		choreLabels = append(choreLabels, r.FindingLabel)
	}
	var out []string
	for _, s := range []struct {
		surface string
		names   []string
	}{
		{"advisory tiers", dedupe(in.advisory)},
		{"kind rows", dedupe(kindLabels)},
		{"chore rows", dedupe(choreLabels)},
	} {
		if len(s.names) == 0 {
			out = append(out, s.surface+": no labels")
		}
		for _, n := range s.names {
			if _, ok := LabelMetaFor(n); !ok {
				out = append(out, s.surface+": "+n+" unregistered")
			}
		}
	}
	return out
}

// editKinds copies every kind by value, so the shared generated descriptors
// stay untouched, and applies edit to each copy pick selects. It fails the test
// when pick selects none, so a row cannot pass by doctoring nothing.
func editKinds(t *testing.T, pick func(dispatchkind.Descriptor) bool, edit func(*dispatchkind.Descriptor)) []*dispatchkind.Descriptor {
	t.Helper()
	var out []*dispatchkind.Descriptor
	hit := false
	for _, d := range dispatchkind.All {
		c := *d
		if pick(c) {
			edit(&c)
			hit = true
		}
		out = append(out, &c)
	}
	if !hit {
		t.Fatal("no kind row matched the doctored field")
	}
	return out
}

// editFirstChore sets the finding label of the first chore row that has one.
func editFirstChore(t *testing.T, label string) []chore.Row {
	t.Helper()
	rows := chore.Rows()
	for i := range rows {
		if rows[i].FindingLabel != "" {
			rows[i].FindingLabel = label
			return rows
		}
	}
	t.Fatal("no chore row has a finding label")
	return nil
}

func TestLabelViolationsRejects(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(t *testing.T, s *surfaces)
		want  []string
	}{
		{"unregistered advisory name", func(_ *testing.T, s *surfaces) {
			s.advisory = append(s.advisory, unregisteredName)
		}, []string{"advisory tiers: " + unregisteredName + " unregistered"}},
		{"no advisory labels", func(_ *testing.T, s *surfaces) {
			s.advisory = nil
		}, []string{"advisory tiers: no labels"}},
		{"patch label", func(t *testing.T, s *surfaces) {
			s.kinds = editKinds(t, func(d dispatchkind.Descriptor) bool { return d.PatchLabel != "" },
				func(d *dispatchkind.Descriptor) { d.PatchLabel = unregisteredName })
		}, []string{"kind rows: " + unregisteredName + " unregistered"}},
		{"de-prefixed finding label rename", func(t *testing.T, s *surfaces) {
			s.kinds = editKinds(t, func(d dispatchkind.Descriptor) bool { return d.FindingLabel == "agent-review-finding" },
				func(d *dispatchkind.Descriptor) { d.FindingLabel = strings.TrimPrefix(d.FindingLabel, "agent-") })
		}, []string{"kind rows: review-finding unregistered"}},
		{"trigger label", func(t *testing.T, s *surfaces) {
			s.kinds = editKinds(t, func(d dispatchkind.Descriptor) bool { return d.TriggerLabel != "" },
				func(d *dispatchkind.Descriptor) { d.TriggerLabel = unregisteredName })
		}, []string{"kind rows: " + unregisteredName + " unregistered"}},
		{"no kind row labels", func(t *testing.T, s *surfaces) {
			s.kinds = editKinds(t, func(dispatchkind.Descriptor) bool { return true }, func(d *dispatchkind.Descriptor) {
				d.FindingLabel, d.PatchLabel, d.TriggerLabel = "", "", ""
			})
		}, []string{"kind rows: no labels"}},
		{"chore finding label", func(t *testing.T, s *surfaces) {
			s.chores = editFirstChore(t, unregisteredName)
		}, []string{"chore rows: " + unregisteredName + " unregistered"}},
		{"no chore labels", func(_ *testing.T, s *surfaces) {
			for i := range s.chores {
				s.chores[i].FindingLabel = ""
			}
		}, []string{"chore rows: no labels"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := defaultSurfaces()
			tc.build(t, &s)
			if got := labelViolations(s); !slices.Equal(got, tc.want) {
				t.Errorf("labelViolations = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestHarnessWrittenLabelsAreRegistered holds every label the harness writes to
// the lib/labels.nix registry, so a new tier or kind label cannot ship
// uncreatable by ensure-create and doctor.
func TestHarnessWrittenLabelsAreRegistered(t *testing.T) {
	if v := labelViolations(defaultSurfaces()); len(v) > 0 {
		t.Errorf("harness-written labels violate the registry: %q", v)
	}
}
