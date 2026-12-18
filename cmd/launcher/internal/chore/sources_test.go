package chore

import (
	"reflect"
	"strings"
	"testing"
)

func TestLoadSources(t *testing.T) {
	t.Run("dependency yields one alerts-scoped Chore", func(t *testing.T) {
		got, err := LoadSources("dependency")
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
		a, _ := LoadSources("dependency")
		a[0].ClassList[0] = "mutated"
		b, _ := LoadSources("dependency")
		if b[0].ClassList[0] != "dependency-bump" {
			t.Fatalf("catalog class list aliased: %v", b[0].ClassList)
		}
	})

	t.Run("empty enables nothing", func(t *testing.T) {
		for _, in := range []string{"", "  \t"} {
			got, err := LoadSources(in)
			if err != nil || got != nil {
				t.Fatalf("LoadSources(%q) = %v, %v; want nil, nil", in, got, err)
			}
		}
	})

	t.Run("consumer-declared name rejected", func(t *testing.T) {
		_, err := LoadSources("dependency bugs")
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
		_, err := LoadSources("-bad")
		if err == nil || !strings.Contains(err.Error(), "SECURITY_SOURCES") {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("duplicate rejected", func(t *testing.T) {
		_, err := LoadSources("dependency dependency")
		if err == nil || !strings.Contains(err.Error(), "SECURITY_SOURCES: duplicate source \"dependency\"") {
			t.Fatalf("got %v", err)
		}
	})
}
