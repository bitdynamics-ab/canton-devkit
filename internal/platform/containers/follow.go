package containers

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"strconv"
)

type FollowLine struct {
	Text   string
	Stream string
}

func Follow(ctx context.Context, container string, opts LogsOptions) (<-chan FollowLine, <-chan error) {
	lines := make(chan FollowLine, 256)
	errs := make(chan error, 1)

	args := []string{"logs", "--follow"}
	if opts.Tail > 0 {
		t := opts.Tail
		if t < 10 {
			t = 10
		}
		if t > 2000 {
			t = 2000
		}
		args = append(args, "--tail", strconv.Itoa(t))
	}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	args = append(args, container)

	cmd := exec.CommandContext(ctx, "docker", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		errs <- fmt.Errorf("docker logs follow stdout pipe: %w", err)
		close(lines)
		close(errs)
		return lines, errs
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		errs <- fmt.Errorf("docker logs follow stderr pipe: %w", err)
		close(lines)
		close(errs)
		return lines, errs
	}
	if err := cmd.Start(); err != nil {
		errs <- fmt.Errorf("docker logs follow start: %w", err)
		close(lines)
		close(errs)
		return lines, errs
	}

	done := make(chan struct{}, 2)
	scan := func(stream string, s *bufio.Scanner) {
		s.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for s.Scan() {
			select {
			case <-ctx.Done():
				done <- struct{}{}
				return
			case lines <- FollowLine{Text: s.Text(), Stream: stream}:
			}
		}
		done <- struct{}{}
	}
	go scan("stdout", bufio.NewScanner(stdout))
	go scan("stderr", bufio.NewScanner(stderr))

	go func() {
		<-done
		<-done
		waitErr := cmd.Wait()
		close(lines)
		if waitErr != nil && ctx.Err() == nil {
			errs <- fmt.Errorf("docker logs %s exited: %w", container, waitErr)
		}
		close(errs)
	}()

	return lines, errs
}
