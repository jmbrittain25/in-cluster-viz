// Package memory keeps a program within the memory its container may use.
package memory

import (
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// Limit returns the container's memory limit in bytes, or 0 if it has none.
func Limit() int64 {
	b, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		b, err = os.ReadFile("/sys/fs/cgroup/memory/memory.limit_in_bytes") // older hosts
	}
	if err != nil {
		return 0
	}
	return parse(string(b))
}

func parse(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 || n > 1<<50 { // "max", or what older hosts say instead
		return 0
	}
	return n
}

// Respect makes Go collect garbage more eagerly as the program nears the
// container's limit, rather than be stopped for passing it. GOMEMLIMIT wins
// if it is set.
func Respect() {
	if n := Limit(); n > 0 && debug.SetMemoryLimit(-1) == math.MaxInt64 {
		debug.SetMemoryLimit(n / 100 * 85)
	}
}

// Share returns most bytes, or less where the container allows so little that
// they would be more than a quarter of it.
func Share(most int) int {
	if n := Limit(); n > 0 {
		return int(min(int64(most), n/4))
	}
	return most
}
