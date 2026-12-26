package harness

import (
	"errors"
	"os"
	"os/exec"
	"time"
)

type Process struct {
	*Call
	h    *Harness
	cmd  *exec.Cmd
	log  string
	done chan error
}

func (h *Harness) StartCLI(logName string, args ...string) *Process {
	h.Helper()
	item, err := h.surface.Command(args)
	h.Must(err)
	log, err := os.Create(h.OutputPath(logName))
	h.Must(err)
	cmd := exec.Command(h.bin, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = h.env, log, log
	h.Must(cmd.Start())
	p := &Process{Call: h.record(item), h: h, cmd: cmd, log: log.Name(), done: make(chan error, 1)}
	go func() {
		p.done <- cmd.Wait()
		_ = log.Close()
	}()
	h.Cleanup(func() { _ = cmd.Process.Kill() })
	return p
}

func (p *Process) Output() string {
	p.h.Helper()
	data, err := os.ReadFile(p.log)
	p.h.Must(err)
	return string(data)
}

func (p *Process) Interrupt() int {
	p.h.Helper()
	p.h.Must(p.cmd.Process.Signal(os.Interrupt))
	select {
	case err := <-p.done:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		p.h.Must(err)
		return 0
	case <-time.After(30 * time.Second):
		p.h.Fatalf("still running 30s after an interrupt\n%s", p.Output())
		return -1
	}
}
