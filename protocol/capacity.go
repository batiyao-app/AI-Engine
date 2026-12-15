package protocol

import "regexp"

// datacenterGPU matches the cards built for data centres. Anything else (a
// gaming or workstation card, Apple silicon, no GPU at all) is consumer
// grade.
var datacenterGPU = regexp.MustCompile(`(?i)\b(H100|H200|H20|H800|A100|A800|A40|A30|A10G?|L40S?|L4|L20|B100|B200|GB200|GH200|V100|T4|Tesla|MI[0-9]{3}X?|Instinct)\b`)

// MaxConcurrent is the most requests an instance with this hardware may run
// at once (owner, 2026-12-15): consumer grade never more than 1; a data
// centre machine one per data centre GPU, at most 8. Batiyao enforces it
// from the hardware the instance enrolled with, whatever the instance asks.
func MaxConcurrent(hw Hardware) int {
	n := 0
	for _, g := range hw.GPUs {
		if !datacenterGPU.MatchString(g.Model) {
			return 1 // one consumer card in the box makes it consumer grade
		}
		n++
	}
	switch {
	case n == 0:
		return 1
	case n > 8:
		return 8
	}
	return n
}
