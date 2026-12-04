package pybridgetest

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

// FreePort returns a loopback port that was free a moment ago, for a service a test starts.
func FreePort(t testing.TB) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	return port
}

// StartService runs one of the real Python services for a test: `python -m module` in `dir`
// on the loopback port, with `env` added to its environment. It returns the address to call,
// stops the service when the test ends and logs its output if the test failed.
func StartService(t testing.TB, python, dir, module string, port int, env ...string) string {
	t.Helper()
	server := exec.Command(python, "-B", "-m", module)
	server.Dir = dir
	server.Env = append(os.Environ(), append(env, "DOCREADER_HOST=127.0.0.1", "CONVERTER_HOST=127.0.0.1",
		"DOCREADER_PORT="+strconv.Itoa(port), "CONVERTER_PORT="+strconv.Itoa(port))...)
	var logs bytes.Buffer
	server.Stdout, server.Stderr = &logs, &logs
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = server.Process.Kill()
		_ = server.Wait()
		if t.Failed() {
			t.Logf("%s output:\n%s", module, logs.String())
		}
	})
	return "http://127.0.0.1:" + strconv.Itoa(port)
}
