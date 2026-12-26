//go:build darwin || linux

package plugin

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The same in a process of its own, as the engine runs it: it goes on, or
// ends with too much memory asked for.
func TestMemoryInAProcess(t *testing.T) {
	sign := func(salt string) string {
		return `
batiyao.plugin.serve(async () => null);
(async () => {
  const k = await crypto.subtle.generateKey({ name: 'RSA-PSS', modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: 'SHA-256' }, false, ['sign', 'verify']);
  await crypto.subtle.sign({ name: 'RSA-PSS', saltLength: ` + salt + ` }, k.privateKey, new Uint8Array(1)).catch((e) => console.log('sign: ' + e.name));
})();`
	}
	for name, code := range map[string]string{
		"nothing":     `batiyao.plugin.serve(async () => null);`,
		"salt 700 MB": sign("700 * 2 ** 20"),
		"salt 2**62":  sign("2 ** 62"),
		"stacks": `
let depth = 0;
const e = new WebAssembly.Instance(new WebAssembly.Module(` + recursing + `), { m: { f() { if (++depth < 40) e.r(900000); } } }).exports;
e.r(900000); console.log('depth ' + depth);
batiyao.plugin.serve(async () => null);`,
	} {
		t.Run(name, func(t *testing.T) {
			cmd, _ := loops(t, code)
			var out bytes.Buffer
			cmd.Stderr = &out
			in, _ := cmd.StdinPipe()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ended := make(chan struct{})
			go func() { _ = cmd.Wait(); close(ended) }()
			alone := false
			select {
			case <-ended:
				alone = true
			case <-time.After(5 * time.Second):
			}
			// Linux counts the test's own memory in what a program it starts
			// has used at most; this is the program's own.
			status, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid))
			_ = in.Close()
			<-ended
			most := int64(300)
			if name == "stacks" {
				most = 1700
			}
			rss := cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss
			if runtime.GOOS == "linux" {
				_, peak, _ := strings.Cut(string(status), "VmHWM:")
				if _, err := fmt.Sscan(peak, &rss); err != nil && !alone {
					t.Fatal(err)
				}
				rss <<= 10
			}
			// Each stack is about 80 MB; forty would be 3 GB.
			if rss>>20 > most || alone && name != "stacks" || strings.Contains(out.String(), "goroutine ") {
				t.Errorf("most memory %d MB, ended by itself: %v, %v\n%.300s", rss>>20, alone, cmd.ProcessState, out.String())
			}
		})
	}
}
