//go:build windows

package acp

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsACPProcessHasHiddenInheritableConsole(t *testing.T) {
	type console struct {
		Handle  uintptr
		Visible bool
	}
	type probe struct {
		Agent console
		Tool  console
	}

	consoleState := func() console {
		getConsoleWindow := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
		handle, _, _ := getConsoleWindow.Call()
		isWindowVisible := windows.NewLazySystemDLL("user32.dll").NewProc("IsWindowVisible")
		visible, _, _ := isWindowVisible.Call(handle)
		return console{Handle: handle, Visible: visible != 0}
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := func(mode string) *exec.Cmd {
		return exec.Command(executable, "-test.run=^TestWindowsACPProcessHasHiddenInheritableConsole$", "--", mode)
	}

	switch os.Args[len(os.Args)-1] {
	case "hreader-tool-console":
		if err := json.NewEncoder(os.Stdout).Encode(consoleState()); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	case "hreader-agent-console":
		child, err := command("hreader-tool-console").Output()
		if err != nil {
			t.Fatal(err)
		}
		state := probe{Agent: consoleState()}
		if err := json.Unmarshal(child, &state.Tool); err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(state); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}

	cmd := command("hreader-agent-console")
	newProcessGuard().configure(cmd)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var state probe
	if err := json.Unmarshal(output, &state); err != nil {
		t.Fatal(err)
	}
	if state.Agent.Handle == 0 || state.Agent.Handle == consoleState().Handle || state.Agent.Visible {
		t.Fatalf("agent did not get a private hidden console: %+v", state.Agent)
	}
	if state.Tool != state.Agent {
		t.Fatalf("tool console %+v did not inherit agent console %+v", state.Tool, state.Agent)
	}
}
