package runner

import (
	"strings"
	"testing"
)

func TestOOMKillString(t *testing.T) {
	const kib = int64(1024)
	tests := []struct {
		name string
		in   OOMKill
		want string
	}{
		{"capped plural", OOMKill{Kills: 2, MemoryMax: 5 * kib * kib * kib}, "memory limit 5g, 2 processes killed by the out-of-memory killer"},
		{"uncapped singular", OOMKill{Kills: 1}, "uncapped, 1 process killed by the out-of-memory killer"},
		{"megabytes", OOMKill{Kills: 1, MemoryMax: 512 * kib * kib}, "memory limit 512m, 1 process killed by the out-of-memory killer"},
		{"terabytes", OOMKill{Kills: 3, MemoryMax: 2 * kib * kib * kib * kib}, "memory limit 2t, 3 processes killed by the out-of-memory killer"},
		{"petabytes", OOMKill{Kills: 1, MemoryMax: kib * kib * kib * kib * kib}, "memory limit 1p, 1 process killed by the out-of-memory killer"},
		{"kilobytes", OOMKill{Kills: 1, MemoryMax: 64 * kib}, "memory limit 64k, 1 process killed by the out-of-memory killer"},
		{"bare bytes", OOMKill{Kills: 1, MemoryMax: 1000}, "memory limit 1000, 1 process killed by the out-of-memory killer"},
		{"largest dividing unit", OOMKill{Kills: 1, MemoryMax: 1536 * kib * kib}, "memory limit 1536m, 1 process killed by the out-of-memory killer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
			if tt.in.MemoryMax > 0 {
				s := tt.in.String()
				lim := strings.Fields(strings.TrimPrefix(s, "memory limit "))[0]
				lim = strings.TrimSuffix(lim, ",")
				back, err := MemoryLimitToBytes(lim)
				if err != nil || back != tt.in.MemoryMax {
					t.Errorf("limit %q parses to %d, %v; want %d", lim, back, err, tt.in.MemoryMax)
				}
			}
		})
	}
}
