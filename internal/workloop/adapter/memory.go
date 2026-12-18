package adapter

import (
	"cmp"
	"context"
	"os"
	"strconv"
	"strings"
)

// MemInfo reads Linux's MemAvailable, the kernel's estimate of what a new
// process can take without swapping. Path is /proc/meminfo unless a test
// says otherwise; where the file is absent, as on a Mac, the reading is
// unknown.
type MemInfo struct{ Path string }

func (m MemInfo) Available(context.Context) (uint64, bool) {
	data, err := os.ReadFile(cmp.Or(m.Path, "/proc/meminfo"))
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		rest, ok := strings.CutPrefix(line, "MemAvailable:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) != 2 || fields[1] != "kB" {
			return 0, false
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		return kb * 1024, err == nil
	}
	return 0, false
}
