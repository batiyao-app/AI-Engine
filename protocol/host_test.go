package protocol

import "testing"

func TestHosting(t *testing.T) {
	consumer := Hardware{GPUs: []GPU{{Model: "NVIDIA GeForce RTX 4090"}}}
	dc := Hardware{GPUs: []GPU{{Model: "NVIDIA H100 80GB HBM3"}}}
	for _, c := range []struct {
		hw         Hardware
		host, want string
		provider   string
	}{
		{consumer, "", HostingConsumer, ""},
		{Hardware{}, "local", HostingConsumer, ""},
		{dc, "", HostingCommercial, ""},
		{consumer, "remote", HostingRemote, ""},
		{dc, "external:openai", HostingExternal, "openai"},
		{consumer, "external:Open AI", HostingRemote, ""}, // unreadable is never local
	} {
		got, p := Hosting(c.hw, c.host)
		if got != c.want || p != c.provider {
			t.Errorf("Hosting(%v, %q) = %q %q, want %q %q", c.hw.GPUs, c.host, got, p, c.want, c.provider)
		}
	}
	if _, _, err := ParseHost("cloud"); err == nil {
		t.Error("ParseHost accepted an unknown class")
	}
}
