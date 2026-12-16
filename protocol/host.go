package protocol

import (
	"fmt"
	"regexp"
	"strings"
)

// Where a tool's work runs, as people are told (owner, 2026-12-16: say how
// it is hosted, plainly; never call one "secure").
const (
	HostingConsumer   = "consumer"   // on the engine's machine, consumer hardware
	HostingCommercial = "commercial" // on the engine's machine, data centre GPUs
	HostingRemote     = "remote"     // on a server the supplier controls elsewhere
	HostingExternal   = "external"   // at a named third-party provider
)

var providerName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,39}$`)

// ParseHost reads a tool's _meta batiyao/host: "" or "local", "remote", or
// "external:<provider>" with a lowercase provider name such as "openai".
// It returns HostingRemote, HostingExternal, or "" for local, and the
// provider for external.
func ParseHost(s string) (class, provider string, err error) {
	switch s = strings.TrimSpace(s); {
	case s == "" || s == "local":
		return "", "", nil
	case s == "remote":
		return HostingRemote, "", nil
	case strings.HasPrefix(s, "external:"):
		p := strings.TrimPrefix(s, "external:")
		if !providerName.MatchString(p) {
			return "", "", fmt.Errorf("batiyao/host %q: the provider is a lowercase name like external:openai", s)
		}
		return HostingExternal, p, nil
	}
	return "", "", fmt.Errorf("batiyao/host %q is not local, remote or external:<provider>", s)
}

// Hosting is where a tool runs, as shown to people: its declared class, or
// for a local tool the class of the machine's enrolled hardware.
func Hosting(hw Hardware, host string) (class, provider string) {
	c, p, err := ParseHost(host)
	if err != nil {
		return HostingRemote, "" // unreadable: never claim it is local
	}
	if c != "" {
		return c, p
	}
	if isDatacenterOnly(hw) {
		return HostingCommercial, ""
	}
	return HostingConsumer, ""
}

func isDatacenterOnly(hw Hardware) bool {
	if len(hw.GPUs) == 0 {
		return false
	}
	for _, g := range hw.GPUs {
		if !datacenterGPU.MatchString(g.Model) {
			return false
		}
	}
	return true
}
