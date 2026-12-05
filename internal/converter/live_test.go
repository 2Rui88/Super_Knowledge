package converter_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"superknowledge/internal/converter"
	"superknowledge/internal/pybridge"
	"superknowledge/internal/pybridge/pybridgetest"
)

// The tests in this file run the client against the real Python package. They need an
// interpreter with the converter's dependency (olefile): name one in SK_TEST_PYTHON, or have
// "python" on PATH. Neither needs LibreOffice: both check what happens without it.

func livePython(t *testing.T) (python, root string) {
	t.Helper()
	python = os.Getenv("SK_TEST_PYTHON")
	if python == "" {
		python = "python"
	}
	if err := exec.Command(python, "-c", "import olefile").Run(); err != nil {
		t.Skipf("no Python with olefile; set SK_TEST_PYTHON: %v", err)
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return python, root
}

func TestTheRealServiceReportsAMissingLibreOffice(t *testing.T) {
	python, root := livePython(t)
	address := pybridgetest.StartService(t, python, root, "converter.server", pybridgetest.FreePort(t),
		"CONVERTER_SOFFICE="+filepath.Join(root, "no-such-soffice"))
	c, err := converter.New(pybridge.Options{URL: address, Timeout: time.Minute, ReadyTimeout: time.Minute, ReadyPoll: 50 * time.Millisecond}, pybridge.Local{})
	if err != nil {
		t.Fatal(err)
	}
	// A service without LibreOffice is up and speaks the protocol; each conversion says why it cannot run.
	if err := c.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, doc := range [][]byte{make([]byte, 512), []byte("not a doc")} {
		if _, err := c.Convert(context.Background(), doc); !errors.Is(err, pybridge.ErrUnavailable) || !strings.Contains(err.Error(), "soffice") {
			t.Fatalf("without LibreOffice: %v", err)
		}
	}
}

func TestTheRealPackageReportsAMissingLibreOffice(t *testing.T) {
	python, root := livePython(t)
	t.Setenv("CONVERTER_SOFFICE", filepath.Join(t.TempDir(), "no-such-soffice"))
	c, err := converter.New(pybridge.Options{Timeout: time.Minute}, pybridge.Local{Python: python, Dir: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Convert(context.Background(), []byte("x")); !errors.Is(err, pybridge.ErrUnavailable) || !strings.Contains(err.Error(), "soffice") {
		t.Fatalf("without LibreOffice: %v", err)
	}
}
