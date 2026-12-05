package converter_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"superknowledge/internal/converter"
	"superknowledge/internal/kb"
	"superknowledge/internal/pybridge"
	"superknowledge/internal/pybridge/pybridgetest"
)

func docx(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	part, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(`<w:document/>`)); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestTheServiceConvertsADoc(t *testing.T) {
	want := docx(t)
	service := pybridgetest.NewService(t, func(r pybridgetest.Request) pybridgetest.Reply {
		if r.Method != "POST" || r.Path != "/convert" || string(r.Body) != "legacy" || r.Token != "Bearer t0k3n" {
			return pybridgetest.Failure(404, "not_found", "unexpected request", false)
		}
		return pybridgetest.Reply{Body: want}
	})
	c, err := converter.New(pybridge.Options{URL: service.URL, Token: "t0k3n", Timeout: time.Second}, pybridge.Local{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Convert(context.Background(), []byte("legacy"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("converted %x: %v", got, err)
	}
}

func TestConversionFailuresAreClassified(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply pybridgetest.Reply
		cause error
	}{
		{"a file that is not a Word 97 document", pybridgetest.Failure(422, "invalid_document", "not a legacy .doc file", false), kb.ErrInvalidWord},
		{"an encrypted file", pybridgetest.Failure(422, "invalid_document", "the Word file is encrypted", false), kb.ErrInvalidWord},
		{"a conversion that timed out", pybridgetest.Failure(502, "conversion_failed", "LibreOffice conversion timed out", true), pybridge.ErrUnavailable},
		{"no LibreOffice", pybridgetest.Failure(503, "dependency_unavailable", "soffice was not found", true), pybridge.ErrUnavailable},
		{"a busy service", pybridgetest.Failure(503, "busy", "converter is busy", true), pybridge.ErrUnavailable},
		{"a result that is not a DOCX", pybridgetest.Reply{Body: []byte("not a zip")}, pybridge.ErrUnavailable},
		{"a package without a Word part", pybridgetest.Reply{Body: zipWithoutWord(t)}, pybridge.ErrUnavailable},
	} {
		service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply { return tc.reply })
		c, _ := converter.New(pybridge.Options{URL: service.URL, Timeout: time.Second}, pybridge.Local{})
		if _, err := c.Convert(context.Background(), []byte("legacy")); !errors.Is(err, tc.cause) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

func zipWithoutWord(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	if _, err := archive.Create("unrelated.txt"); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestEmptyAndOversizedDocumentsNeverReachTheService(t *testing.T) {
	service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply { return pybridgetest.Reply{} })
	c, _ := converter.New(pybridge.Options{URL: service.URL, Timeout: time.Second}, pybridge.Local{})
	for _, doc := range [][]byte{nil, make([]byte, kb.MaxWordBytes+1)} {
		if _, err := c.Convert(context.Background(), doc); !errors.Is(err, kb.ErrInvalidWord) {
			t.Fatalf("document of %d bytes: %v", len(doc), err)
		}
	}
	if requests := service.Requests(); len(requests) != 0 {
		t.Fatalf("%d requests were sent", len(requests))
	}
}

func TestCheckNamesBothProtocols(t *testing.T) {
	service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply {
		return pybridgetest.Reply{Body: []byte(`{"service":"converter-v0","available":false}`)}
	})
	c, _ := converter.New(pybridge.Options{URL: service.URL, Timeout: time.Second, ReadyTimeout: time.Second, ReadyPoll: 50 * time.Millisecond}, pybridge.Local{})
	if err := c.Check(context.Background()); !errors.Is(err, pybridge.ErrUnavailable) || !strings.Contains(err.Error(), converter.Service) {
		t.Fatalf("check against another protocol: %v", err)
	}
}

func TestTheLocalPackageConvertsAndFailsTheSameWay(t *testing.T) {
	want := docx(t)
	output := filepath.Join(t.TempDir(), "result.docx")
	if err := os.WriteFile(output, want, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := converter.New(pybridge.Options{Timeout: 10 * time.Second}, pybridge.Local{Python: pybridgetest.Python(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pybridgetest.SetOutput(t, output)
	if got, err := c.Convert(ctx, []byte("legacy")); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("converted %x: %v", got, err)
	}
	for _, tc := range []struct {
		mode  string
		cause error
	}{
		{pybridgetest.ModeInvalid, kb.ErrInvalidWord},
		{pybridgetest.ModeUnavailable, pybridge.ErrUnavailable},
		{pybridgetest.ModeFailed, pybridge.ErrUnavailable},
		{pybridgetest.ModeCrash, pybridge.ErrUnavailable},
		{pybridgetest.ModeGarbage, pybridge.ErrUnavailable},
	} {
		pybridgetest.SetMode(t, tc.mode)
		if _, err := c.Convert(ctx, []byte("legacy")); !errors.Is(err, tc.cause) {
			t.Fatalf("mode %s: %v", tc.mode, err)
		}
	}
}
