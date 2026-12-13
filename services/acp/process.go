package acp

import "os/exec"

type processGuard interface {
	configure(*exec.Cmd)
	attach(*exec.Cmd) error
	kill(*exec.Cmd)
}
