//go:build windows

package darbuild

import "os/exec"

func cancelWithChildren(*exec.Cmd) {}
