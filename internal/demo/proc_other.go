//go:build !linux

package demo

import "os/exec"

// Elsewhere (the demo image is Linux, this is for trying it out) each child
// is simply waited for.
func start(cmd *exec.Cmd) (Process, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &proc{p: cmd.Process, done: make(chan struct{})}
	go func() { cmd.Wait(); close(p.done) }()
	return p, nil
}
