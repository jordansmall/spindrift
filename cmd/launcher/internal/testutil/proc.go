package testutil

import (
	"os"
	"strconv"
	"strings"
)

// PidGone reports whether pid is dead; a zombie counts, since a container's
// PID 1 may not reap. An unparsable stat reads as not gone.
func PidGone(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	s := string(b)
	i := strings.LastIndex(s, ")")
	if i < 0 || i+2 >= len(s) {
		return false
	}
	return s[i+2] == 'Z'
}

// RecordedPid reads the pid a test shim wrote to file, or 0 if it has not yet.
func RecordedPid(file string) int {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}
