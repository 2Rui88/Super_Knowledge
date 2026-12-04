package pybridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Command is the subprocess transport: the Python package is started for every call, which
// costs an interpreter start each time and needs no deployment.
type Command struct {
	python  string
	dir     string
	pkg     string
	timeout time.Duration  // longest wait for the result
	grace   time.Duration  // further time for the package to stop after the timeout
	exits   map[int]string // exit codes of the command line, as error codes
}

// Run starts the package once with `args`, feeds it `input` and returns what it wrote to
// stdout. Diagnostics on stderr become the message of the failure.
//
// When the time is up the package is ended. A process it started itself can outlive it and
// keep the output pipes open; the grace period bounds the wait for those, so that a caller
// sees a timeout instead of hanging behind a leftover process.
func (c *Command) Run(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, c.timeout+c.grace)
	defer cancel()
	python := c.python
	if python == "" {
		python = "python"
	}
	cmd := exec.CommandContext(ctx, python, append([]string{"-B", "-m", c.pkg}, args...)...)
	cmd.Dir = c.dir
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = c.grace
	data, err := cmd.Output()
	if err == nil {
		return data, nil
	}
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if ctx.Err() != nil {
		return nil, &Fault{Code: "timeout", Message: fmt.Sprintf("no result within %s", c.timeout+c.grace)}
	}
	return nil, c.failure(err, stderr.String())
}

// failure turns a failed run into the fault its exit code reports. Whether the interpreter ran
// at all is told by the error: only a run that started has an exit status.
func (c *Command) failure(err error, stderr string) *Fault {
	if errors.Is(err, context.DeadlineExceeded) {
		return &Fault{Code: "timeout", Message: fmt.Sprintf("no result within %s", c.timeout)}
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		// The interpreter itself could not run: it is missing, not executable or built for
		// another system. That is the environment, not the document.
		return &Fault{Code: "dependency_unavailable", Message: "Python interpreter could not be run: " + err.Error()}
	}
	if strings.Contains(stderr, "No module named") {
		// Python ends with code 1 when a module is missing, the code the command line uses for an
		// invalid document. A missing package is a dependency problem, not a verdict on the file.
		return &Fault{Code: "dependency_unavailable", Message: diagnostic(stderr)}
	}
	if code := c.exits[exit.ExitCode()]; code != "" {
		return &Fault{Code: code, Message: diagnostic(stderr)}
	}
	return &Fault{Code: "internal_error", Message: strings.TrimSpace(exit.String() + ": " + diagnostic(stderr))}
}

// diagnostic is the last line written to stderr, without the error code the command line
// puts in front of its message.
func diagnostic(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if code, message, found := strings.Cut(line, ": "); found && code != "" && strings.Trim(code, "abcdefghijklmnopqrstuvwxyz_") == "" {
		return message
	}
	return line
}
