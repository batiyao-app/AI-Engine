package protocol

import "testing"

func TestMaxConcurrent(t *testing.T) {
	gpu := func(models ...string) Hardware {
		var hw Hardware
		for _, m := range models {
			hw.GPUs = append(hw.GPUs, GPU{Vendor: "nvidia", Model: m})
		}
		return hw
	}
	for _, c := range []struct {
		hw   Hardware
		want int
	}{
		{Hardware{}, 1},
		{gpu("NVIDIA GeForce RTX 4090"), 1},
		{gpu("NVIDIA GeForce RTX 4090", "NVIDIA GeForce RTX 4090"), 1},
		{Hardware{GPUs: []GPU{{Vendor: "apple", Model: "Apple M3 Max"}}}, 1},
		{gpu("NVIDIA RTX 6000 Ada Generation"), 1},
		{gpu("NVIDIA H100 80GB HBM3"), 1},
		{gpu("NVIDIA A100-SXM4-80GB", "NVIDIA A100-SXM4-80GB"), 2},
		{gpu("NVIDIA H100 80GB HBM3", "NVIDIA GeForce RTX 4090"), 1},
		{gpu("NVIDIA L40S", "NVIDIA L40S", "NVIDIA L40S", "NVIDIA L40S", "NVIDIA L40S", "NVIDIA L40S", "NVIDIA L40S", "NVIDIA L40S", "NVIDIA L40S"), 8},
	} {
		if got := MaxConcurrent(c.hw); got != c.want {
			t.Errorf("%+v = %d, want %d", c.hw.GPUs, got, c.want)
		}
	}
}
