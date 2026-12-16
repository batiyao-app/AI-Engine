package engine

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A second `run` on the same home is refused, and names the first.
func TestOneRunPerHome(t *testing.T) {
	e := &Engine{home: t.TempDir()}
	release, err := e.lockRun()
	if err != nil {
		t.Fatal(err)
	}
	// Another process: flock is per open file, so a child is the real test.
	if os.Getenv("BATIYAO_LOCK_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=TestOneRunPerHomeChild")
		cmd.Env = append(os.Environ(), "BATIYAO_LOCK_CHILD="+e.home)
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), "already running (pid "+itoa(os.Getpid())+")") {
			t.Errorf("second process wasn't refused: %s", out)
		}
	}
	// Also refused in this process (a second open file).
	var er *ErrRunning
	if _, err := e.lockRun(); !errors.As(err, &er) {
		t.Errorf("second lock: %v", err)
	}
	release()
	// Once the first lets go, a new run starts.
	r2, err := e.lockRun()
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	r2()
}

func TestOneRunPerHomeChild(t *testing.T) {
	home := os.Getenv("BATIYAO_LOCK_CHILD")
	if home == "" {
		t.Skip("child only")
	}
	_, err := (&Engine{home: home}).lockRun()
	if err == nil {
		t.Fatal("got the lock")
	}
	os.Stdout.WriteString(err.Error() + "\n")
}

func itoa(n int) string {
	return strings.TrimSpace(strings.Repeat(" ", 0) + func() string {
		b := []byte{}
		for n > 0 {
			b = append([]byte{byte('0' + n%10)}, b...)
			n /= 10
		}
		return string(b)
	}())
}
