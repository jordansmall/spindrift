package runtimetrust

import (
	"slices"
	"testing"
)

func TestTable_NamesEachRuntimeWithDistinctVariables(t *testing.T) {
	want := map[string]string{
		"OpenSSL-based tools": "SSL_CERT_FILE",
		"git":                 "GIT_SSL_CAINFO",
		"Node":                "NODE_EXTRA_CA_CERTS",
	}
	seen := map[string]bool{}
	for _, rt := range Table {
		if rt.Name == "" || len(rt.Vars) == 0 {
			t.Errorf("row %+v needs a name and at least one variable", rt)
		}
		for _, v := range rt.Vars {
			if seen[v] {
				t.Errorf("variable %s appears in two rows", v)
			}
			seen[v] = true
		}
		v, ok := want[rt.Name]
		if ok && !slices.Contains(rt.Vars, v) {
			t.Errorf("row %s has variables %v, want %s", rt.Name, rt.Vars, v)
		}
		delete(want, rt.Name)
	}
	for name := range want {
		t.Errorf("no row for %s", name)
	}
}
