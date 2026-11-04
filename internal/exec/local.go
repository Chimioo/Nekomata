package exec

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// PlatformInfo describes an executor (Plan 14 §5).
type PlatformInfo struct {
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
	Shell   string   `json:"shell"`
	Sandbox string   `json:"sandbox"`
	Tools   []string `json:"tools"`
}

// Executor runs commands and exposes platform facts.
type Executor interface {
	ID() string
	Platform() PlatformInfo
	Run(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (stdout, stderr string, exitCode int, err error)
}

// LocalExecutor runs commands on this machine. The sandbox package applies
// path rules; this type only enforces timeouts and process-tree cleanup.
type LocalExecutor struct {
	ExecutorID string
	ShellBin   string
	ExtraEnv   []string
}

func NewLocal() *LocalExecutor { return &LocalExecutor{ExecutorID: "local"} }

func (e *LocalExecutor) ID() string {
	if e.ExecutorID == "" {
		return "local"
	}
	return e.ExecutorID
}

func (e *LocalExecutor) Platform() PlatformInfo {
	return PlatformInfo{
		OS: runtime.GOOS, Arch: runtime.GOARCH, Shell: shellName(e.ShellBin),
		Sandbox: "none", Tools: nil,
	}
}

func shellName(bin string) string {
	if bin != "" {
		return bin
	}
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "sh"
}

func (e *LocalExecutor) commandLine(command string) (string, []string) {
	bin := e.ShellBin
	if bin == "" {
		if runtime.GOOS == "windows" {
			if _, err := exec.LookPath("powershell"); err == nil {
				bin = "powershell"
				return bin, []string{"-NoProfile", "-NonInteractive", "-Command", command}
			}
			bin = "cmd"
			return bin, []string{"/C", command}
		}
		bin = shellName("")
		return bin, []string{"-c", command}
	}
	return bin, []string{"-c", command}
}

func (e *LocalExecutor) Run(ctx context.Context, command, cwd string, env []string, timeout time.Duration) (string, string, int, error) {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bin, args := e.commandLine(command)
	cmd := exec.CommandContext(runCtx, bin, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = append(os.Environ(), e.ExtraEnv...)
	cmd.Env = append(cmd.Env, env...)
	prepareCommand(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if runCtx.Err() == context.DeadlineExceeded {
		killTree(cmd)
		return stdout.String(), stderr.String(), 124, fmt.Errorf("command timed out after %s", timeout)
	}
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
			err = nil
		} else if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
			err = nil
		}
	}
	return stdout.String(), stderr.String(), code, err
}

var _ = fmt.Sprint
