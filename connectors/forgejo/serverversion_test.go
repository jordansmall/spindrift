package main

import (
	"testing"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

func TestServerVersionAnswersTheRawStringAndMajor(t *testing.T) {
	for _, tc := range []struct {
		version string
		major   int
	}{
		{"15.0.0+gitea-1.22.0", 15},
		{"18.0.0+gitea-1.22.0", 18},
		{"v11.0.1", 11},
		{"1.22.0", 1},
	} {
		t.Run(tc.version, func(t *testing.T) {
			serveForgejo(t, tc.version, 3)
			got, err := serverVersion(ftgt)
			if err != nil || got != (forge.ServerVersion{Version: tc.version, Major: tc.major}) {
				t.Fatalf("serverVersion = %+v, %v", got, err)
			}
		})
	}
}

func TestServerVersionUnreadableIsPermanent(t *testing.T) {
	for _, version := range []string{"garbage", "", "v", "-18.0.0"} {
		t.Run(version, func(t *testing.T) {
			serveForgejo(t, version, 3)
			_, err := serverVersion(ftgt)
			wantClass(t, err, connector.Permanent)
		})
	}
}

func TestServerVersionReadsOncePerInstance(t *testing.T) {
	f := serveForgejo(t, "18.0.0", 3)
	for range 3 {
		if _, err := serverVersion(ftgt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := serverVersion(ftgt); err != nil {
		t.Fatal(err)
	}
	gets := 0
	for _, r := range *f.requests {
		if r.URL == versionURL {
			gets++
		}
	}
	if gets != 1 {
		t.Fatalf("version GETs = %d, want 1", gets)
	}
}
