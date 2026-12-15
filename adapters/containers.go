package adapters

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Containers on this machine are reached by name, at their address on
// their own Docker network: they publish no port, and nothing is opened.
var containerAddrs = struct {
	sync.Mutex
	m map[string]cachedAddr
}{m: map[string]cachedAddr{}}

type cachedAddr struct {
	ip   string
	when time.Time
}

// containerURL is http://<ip>:<port> for a running container. An address
// is remembered for a minute; a container that restarted gets a new one.
func containerURL(ctx context.Context, name string, port int) (string, error) {
	containerAddrs.Lock()
	c, ok := containerAddrs.m[name]
	containerAddrs.Unlock()
	if !ok || time.Since(c.when) > time.Minute {
		out, err := exec.CommandContext(ctx, "docker", "inspect", "-f",
			"{{if .State.Running}}{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}{{end}}", name).Output()
		if err != nil {
			return "", fmt.Errorf("container %s: %v", name, err)
		}
		f := strings.Fields(string(out))
		if len(f) == 0 {
			return "", fmt.Errorf("container %s is not running", name)
		}
		c = cachedAddr{ip: f[0], when: time.Now()}
		containerAddrs.Lock()
		containerAddrs.m[name] = c
		containerAddrs.Unlock()
	}
	return fmt.Sprintf("http://%s:%d", c.ip, port), nil
}

func forgetContainer(name string) {
	containerAddrs.Lock()
	delete(containerAddrs.m, name)
	containerAddrs.Unlock()
}
