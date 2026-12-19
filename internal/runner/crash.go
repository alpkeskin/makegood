//go:build crashtest

package runner

import (
	"os"
	"strconv"
	"sync/atomic"
)

// The process kills itself at the Nth crash point, with no chance to clean up.
func init() {
	at, _ := strconv.ParseInt(os.Getenv("MAKEGOOD_CRASH_AT"), 10, 64)
	var n atomic.Int64
	crashPoint = func() {
		if at > 0 && n.Add(1) == at {
			p, _ := os.FindProcess(os.Getpid())
			_ = p.Kill()
			select {}
		}
	}
}
