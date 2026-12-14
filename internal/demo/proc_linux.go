package demo

import (
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
)

// In a container the supervisor is process 1. Any program whose parent dies is
// handed to process 1, which has to collect it when it ends, or it stays a
// zombie. So on Linux one loop collects every ended child, ours or not, and
// tells the ones we started. (exec.Cmd.Wait can't be used beside such a loop:
// the loop might collect the child first.)
var reaper struct {
	once sync.Once
	mu   sync.Mutex
	ours map[int]*proc
}

func start(cmd *exec.Cmd) (Process, error) {
	reaper.once.Do(func() {
		reaper.ours = map[int]*proc{}
		ended := make(chan os.Signal, 1)
		signal.Notify(ended, syscall.SIGCHLD)
		go reap(ended)
	})
	// Holding the lock from start to bookkeeping means the loop can't look the
	// child up before it is written down, even if it ends at once.
	reaper.mu.Lock()
	defer reaper.mu.Unlock()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &proc{p: cmd.Process, done: make(chan struct{})}
	reaper.ours[cmd.Process.Pid] = p
	return p, nil
}

func reap(ended <-chan os.Signal) {
	for range ended {
		for {
			var ws syscall.WaitStatus
			pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
			if pid <= 0 || err != nil {
				break
			}
			reaper.mu.Lock()
			if p, ok := reaper.ours[pid]; ok {
				delete(reaper.ours, pid)
				close(p.done)
			}
			reaper.mu.Unlock()
		}
	}
}
