package chore

import (
	"reflect"
	"strings"
	"testing"
)

func TestLoadSources(t *testing.T) {
	t.Run("dependency yields one alerts-scoped Chore", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "dependency"})
		if err != nil {
			t.Fatalf("LoadSources: %v", err)
		}
		want := []Chore{{
			Name:      "dependency",
			AlertKind: "dependency",
			ClassList: []string{"dependency-bump", "no-patch", "other"},
		}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("each call returns a fresh class list", func(t *testing.T) {
		a, _ := LoadSources(Knobs{Chores: "dependency"})
		a[0].ClassList[0] = "mutated"
		b, _ := LoadSources(Knobs{Chores: "dependency"})
		if b[0].ClassList[0] != "dependency-bump" {
			t.Fatalf("catalog class list aliased: %v", b[0].ClassList)
		}
	})

	t.Run("empty enables nothing", func(t *testing.T) {
		for _, in := range []string{"", "  \t"} {
			got, err := LoadSources(Knobs{Chores: in})
			if err != nil || got != nil {
				t.Fatalf("LoadSources(%q) = %v, %v; want nil, nil", in, got, err)
			}
		}
	})

	t.Run("consumer-declared name rejected", func(t *testing.T) {
		_, err := LoadSources(Knobs{Chores: "dependency bugs"})
		if err == nil {
			t.Fatal("want error")
		}
		for _, s := range []string{"SECURITY_SOURCES", `"bugs"`, "Consumer cannot declare a Security source", "dependency"} {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("error %q missing %q", err, s)
			}
		}
	})

	t.Run("invalid name rejected", func(t *testing.T) {
		_, err := LoadSources(Knobs{Chores: "-bad"})
		if err == nil || !strings.Contains(err.Error(), "SECURITY_SOURCES") {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("duplicate rejected", func(t *testing.T) {
		_, err := LoadSources(Knobs{Chores: "dependency dependency"})
		if err == nil || !strings.Contains(err.Error(), "SECURITY_SOURCES: duplicate source \"dependency\"") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestLoadSources_Classes(t *testing.T) {
	t.Run("allow-list becomes the source's PromotionClasses", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "dependency", Classes: "dependency=dependency-bump"})
		if err != nil {
			t.Fatalf("LoadSources: %v", err)
		}
		if want := []string{"dependency-bump"}; !reflect.DeepEqual(got[0].PromotionClasses, want) {
			t.Fatalf("PromotionClasses = %v, want %v", got[0].PromotionClasses, want)
		}
	})

	t.Run("no entry means no promotion", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "dependency"})
		if err != nil || got[0].PromotionClasses != nil {
			t.Fatalf("LoadSources = %+v, %v; want nil PromotionClasses", got, err)
		}
	})

	// As chore.Load: with nothing enabled the other knobs configure nothing.
	t.Run("no source enabled parses no allow-list", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "", Classes: "dependency=no-patch"})
		if err != nil || got != nil {
			t.Fatalf("LoadSources = %v, %v; want nil, nil", got, err)
		}
	})

	rejected := []struct {
		name, classes string
		want          []string
	}{
		{"a class off the source's list", "dependency=made-up", []string{"SECURITY_SOURCE_CLASSES", `"made-up"`, "classList"}},
		{"a source that is not a built-in", "bogus=dependency-bump", []string{"SECURITY_SOURCE_CLASSES", `"bogus"`, "not a built-in"}},
		{"a malformed entry", "dependency", []string{"SECURITY_SOURCE_CLASSES", "missing '='"}},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadSources(Knobs{Chores: "dependency", Classes: tc.classes})
			if err == nil {
				t.Fatal("want error")
			}
			for _, s := range tc.want {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q missing %q", err, s)
				}
			}
		})
	}
}

func TestLoadSources_CodeSource(t *testing.T) {
	t.Run("code alone loads an alerts-scoped Chore", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "code"})
		if err != nil {
			t.Fatalf("LoadSources: %v", err)
		}
		if len(got) != 1 || got[0].Name != "code" || got[0].AlertKind != "code" {
			t.Fatalf("LoadSources = %+v, want one code source reading code alerts", got)
		}
		if want := []string{"code-fix", "false-positive", "other"}; !reflect.DeepEqual(got[0].ClassList, want) {
			t.Fatalf("ClassList = %v, want %v", got[0].ClassList, want)
		}
	})

	t.Run("the default allow-list promotes nothing for code", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "dependency code", Classes: "dependency=dependency-bump"})
		if err != nil {
			t.Fatalf("LoadSources: %v", err)
		}
		if got[1].Name != "code" || got[1].PromotionClasses != nil {
			t.Fatalf("code source = %+v, want nil PromotionClasses", got[1])
		}
	})

	t.Run("code-fix may be allow-listed", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "code", Classes: "code=code-fix"})
		if err != nil {
			t.Fatalf("LoadSources: %v", err)
		}
		if want := []string{"code-fix"}; !reflect.DeepEqual(got[0].PromotionClasses, want) {
			t.Fatalf("PromotionClasses = %v, want %v", got[0].PromotionClasses, want)
		}
	})

	for _, class := range []string{"false-positive", "other"} {
		t.Run(class+" is rejected on the allow-list", func(t *testing.T) {
			_, err := LoadSources(Knobs{Chores: "code", Classes: "code=" + class})
			if err == nil || !strings.Contains(err.Error(), `class "`+class+`" never promotes`) {
				t.Fatalf("err = %v, want a never-promotes rejection of %q", err, class)
			}
		})
	}
}

func TestLoadSources_SeverityKnobs(t *testing.T) {
	t.Run("unset considers every severity and maps none", func(t *testing.T) {
		got, err := LoadSources(Knobs{Chores: "dependency"})
		if err != nil || got[0].SeverityFloor != "" || got[0].SeverityPriorities != nil {
			t.Fatalf("LoadSources = %+v, %v; want no floor and no priorities", got, err)
		}
	})

	t.Run("floor and priorities reach the source", func(t *testing.T) {
		got, err := LoadSources(Knobs{
			Chores: "dependency", SeverityFloor: "medium",
			SeverityPriorities: "critical=agent-priority-critical  high=agent-priority-high low=agent-priority-low",
		})
		if err != nil {
			t.Fatalf("LoadSources: %v", err)
		}
		want := map[string]string{"critical": "agent-priority-critical", "high": "agent-priority-high", "low": "agent-priority-low"}
		if got[0].SeverityFloor != "medium" || !reflect.DeepEqual(got[0].SeverityPriorities, want) {
			t.Fatalf("got floor %q, priorities %v; want medium, %v", got[0].SeverityFloor, got[0].SeverityPriorities, want)
		}
	})

	t.Run("each source gets its own priorities map", func(t *testing.T) {
		a, _ := LoadSources(Knobs{Chores: "dependency", SeverityPriorities: "high=agent-priority-high"})
		a[0].SeverityPriorities["high"] = "mutated"
		b, _ := LoadSources(Knobs{Chores: "dependency", SeverityPriorities: "high=agent-priority-high"})
		if b[0].SeverityPriorities["high"] != "agent-priority-high" {
			t.Fatalf("priorities aliased: %v", b[0].SeverityPriorities)
		}
	})

	t.Run("no source enabled parses neither knob", func(t *testing.T) {
		got, err := LoadSources(Knobs{SeverityFloor: "bogus", SeverityPriorities: "bogus"})
		if err != nil || got != nil {
			t.Fatalf("LoadSources = %v, %v; want nil, nil", got, err)
		}
	})

	rejected := []struct {
		name  string
		knobs Knobs
		want  []string
	}{
		{"a floor in the wrong case", Knobs{SeverityFloor: "High"}, []string{"SECURITY_SEVERITY_FLOOR", `"High"`}},
		{"an unknown severity", Knobs{SeverityPriorities: "severe=agent-priority-high"}, []string{"SECURITY_SEVERITY_PRIORITIES", `"severe"`}},
		{"a repeated severity", Knobs{SeverityPriorities: "high=agent-priority-high high=agent-priority-low"}, []string{"SECURITY_SEVERITY_PRIORITIES", `duplicate severity "high"`}},
		{"a malformed entry", Knobs{SeverityPriorities: "high"}, []string{"SECURITY_SEVERITY_PRIORITIES", `"high"`, "missing '='"}},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			tc.knobs.Chores = "dependency"
			_, err := LoadSources(tc.knobs)
			if err == nil {
				t.Fatal("want error")
			}
			for _, s := range tc.want {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q missing %q", err, s)
				}
			}
		})
	}
}
