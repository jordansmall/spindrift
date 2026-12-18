package chore

import (
	"reflect"
	"strings"
	"testing"
)

func TestLoadSources(t *testing.T) {
	t.Run("dependency yields one alerts-scoped Chore", func(t *testing.T) {
		got, err := LoadSources("dependency", "")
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
		a, _ := LoadSources("dependency", "")
		a[0].ClassList[0] = "mutated"
		b, _ := LoadSources("dependency", "")
		if b[0].ClassList[0] != "dependency-bump" {
			t.Fatalf("catalog class list aliased: %v", b[0].ClassList)
		}
	})

	t.Run("empty enables nothing", func(t *testing.T) {
		for _, in := range []string{"", "  \t"} {
			got, err := LoadSources(in, "")
			if err != nil || got != nil {
				t.Fatalf("LoadSources(%q) = %v, %v; want nil, nil", in, got, err)
			}
		}
	})

	t.Run("consumer-declared name rejected", func(t *testing.T) {
		_, err := LoadSources("dependency bugs", "")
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
		_, err := LoadSources("-bad", "")
		if err == nil || !strings.Contains(err.Error(), "SECURITY_SOURCES") {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("duplicate rejected", func(t *testing.T) {
		_, err := LoadSources("dependency dependency", "")
		if err == nil || !strings.Contains(err.Error(), "SECURITY_SOURCES: duplicate source \"dependency\"") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestLoadSources_Classes(t *testing.T) {
	t.Run("allow-list becomes the source's PromotionClasses", func(t *testing.T) {
		got, err := LoadSources("dependency", "dependency=dependency-bump")
		if err != nil {
			t.Fatalf("LoadSources: %v", err)
		}
		if want := []string{"dependency-bump"}; !reflect.DeepEqual(got[0].PromotionClasses, want) {
			t.Fatalf("PromotionClasses = %v, want %v", got[0].PromotionClasses, want)
		}
	})

	t.Run("no entry means no promotion", func(t *testing.T) {
		got, err := LoadSources("dependency", "")
		if err != nil || got[0].PromotionClasses != nil {
			t.Fatalf("LoadSources = %+v, %v; want nil PromotionClasses", got, err)
		}
	})

	// As chore.Load: with nothing enabled the other knobs configure nothing.
	t.Run("no source enabled parses no allow-list", func(t *testing.T) {
		got, err := LoadSources("", "dependency=no-patch")
		if err != nil || got != nil {
			t.Fatalf("LoadSources = %v, %v; want nil, nil", got, err)
		}
	})

	rejected := []struct {
		name, classes string
		want          []string
	}{
		{"no-patch is never promotable", "dependency=no-patch", []string{"SECURITY_SOURCE_CLASSES", `"no-patch"`, "never promotes"}},
		{"other is never promotable", "dependency=dependency-bump,other", []string{"SECURITY_SOURCE_CLASSES", `"other"`, "never promotes"}},
		{"a class off the source's list", "dependency=made-up", []string{"SECURITY_SOURCE_CLASSES", `"made-up"`, "classList"}},
		{"a source that is not a built-in", "bogus=dependency-bump", []string{"SECURITY_SOURCE_CLASSES", `"bogus"`, "not a built-in"}},
		{"a malformed entry", "dependency", []string{"SECURITY_SOURCE_CLASSES", "missing '='"}},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadSources("dependency", tc.classes)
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
