package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// liveChildren lists this process's children from /proc (every thread's
// list: a child belongs to the thread that started it).
func liveChildren() []int {
	files, _ := filepath.Glob("/proc/self/task/*/children")
	var out []int
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, s := range strings.Fields(string(b)) {
			if pid, err := strconv.Atoi(s); err == nil {
				out = append(out, pid)
			}
		}
	}
	return out
}
