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

func TestTenCharacterNames(t *testing.T) {
	for _, n := range []string{"Batiyao-JTYXW", "Batiyao-2XW39", "Batiyao-ABCD", "Batiyao-ABCDEF", "Batiyao-7K3MQ9X2TD"} {
		if !ValidName(n) {
			t.Errorf("%s should be valid", n)
		}
	}
	for _, n := range []string{"Batiyao-ABCDEFG", "Batiyao-ABCDEFGHJ", "Batiyao-ABCDEFGHJKM", "Batiyao-7K3MQ9X2TI", "Batiyao-abc"} {
		if ValidName(n) {
			t.Errorf("%s should be refused", n)
		}
	}
	n, err := NewName(NameLength)
	if err != nil || len(n) != len("Batiyao-")+10 || !ValidName(n) {
		t.Errorf("NewName(10) = %q, %v", n, err)
	}
	if n, _ := NewName(5); len(n) != len("Batiyao-")+5 {
		t.Errorf("NewName(5) = %q", n)
	}
}
