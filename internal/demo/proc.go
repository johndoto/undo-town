package demo

import (
	"os"
	"os/exec"
)

// Command starts a program with the supervisor's own output, so its log lines
// go wherever the container's go.
func Command(env []string, name string, args ...string) func() (Process, error) {
	return func() (Process, error) {
		cmd := exec.Command(name, args...)
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return start(cmd)
	}
}

// proc is a started program. done is closed by whoever collects its exit.
type proc struct {
	p    *os.Process
	done chan struct{}
}

func (p *proc) Done() <-chan struct{} { return p.done }

func (p *proc) Pid() int { return p.p.Pid }

func (p *proc) Signal(sig os.Signal) error {
	select {
	case <-p.done:
		return os.ErrProcessDone
	default:
		return p.p.Signal(sig)
	}
}
