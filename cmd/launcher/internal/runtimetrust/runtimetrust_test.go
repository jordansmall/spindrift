package runtimetrust

import (
	"slices"
	"testing"
)

func TestTable_NamesEachRuntimeWithItsExport(t *testing.T) {
	want := map[string]string{
		OpenSSL: "SSL_CERT_FILE",
		Git:     "GIT_SSL_CAINFO",
		Node:    "NODE_EXTRA_CA_CERTS",
		Go:      "SSL_CERT_FILE",
		DotNet:  "SSL_CERT_FILE",
		Cargo:   "CARGO_HTTP_CAINFO",
		JVM:     "JAVA_TOOL_OPTIONS",
	}
	seen := map[string]bool{}
	for _, rt := range Table {
		if rt.Name == "" || (len(rt.Vars) == 0 && rt.Artifact == nil) {
			t.Errorf("row %+v needs a name and at least one export", rt)
		}
		if seen[rt.Name] {
			t.Errorf("runtime %s has two rows", rt.Name)
		}
		seen[rt.Name] = true
		v, ok := want[rt.Name]
		if !ok {
			continue
		}
		if rt.Artifact != nil {
			if rt.Artifact.Var != v {
				t.Errorf("row %s exports %s, want %s", rt.Name, rt.Artifact.Var, v)
			}
		} else if !slices.Contains(rt.Vars, v) {
			t.Errorf("row %s has variables %v, want %s", rt.Name, rt.Vars, v)
		}
		delete(want, rt.Name)
	}
	for name := range want {
		t.Errorf("no row for %s", name)
	}
	if jvm, _ := Lookup(JVM); jvm.Artifact == nil {
		t.Error("the JVM row needs a generated artifact")
	}
}

func TestLookup_KeyedByRuntimeName(t *testing.T) {
	if _, ok := Lookup(Node); !ok {
		t.Error("Node not found")
	}
	if _, ok := Lookup("npm"); ok {
		t.Error("an ecosystem name must not resolve")
	}
}
