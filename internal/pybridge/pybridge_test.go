package pybridge_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"superknowledge/internal/pybridge"
	"superknowledge/internal/pybridge/pybridgetest"
)

var exits = map[int]string{1: "invalid_document", 2: "dependency_unavailable"}

var invalid = errors.New("invalid document")

func remote(t testing.TB, answer func(pybridgetest.Request) pybridgetest.Reply, options pybridge.Options) *pybridge.Link {
	t.Helper()
	service := pybridgetest.NewService(t, answer)
	options.URL = service.URL + "/"
	if options.Timeout == 0 {
		options.Timeout = 10 * time.Second
	}
	options.ReadyTimeout = options.Timeout
	link, err := pybridge.Open("docreader", options, pybridge.Local{}, exits)
	if err != nil {
		t.Fatal(err)
	}
	return link
}

func local(t testing.TB, options pybridge.Options) *pybridge.Link {
	t.Helper()
	if options.Timeout == 0 {
		options.Timeout = 10 * time.Second
	}
	link, err := pybridge.Open("docreader", options, pybridge.Local{Python: pybridgetest.Python(t)}, exits)
	if err != nil {
		t.Fatal(err)
	}
	return link
}

func TestTheServiceReceivesTheCallAndItsReplyComesBack(t *testing.T) {
	var received pybridgetest.Request
	link := remote(t, func(r pybridgetest.Request) pybridgetest.Reply {
		received = r
		return pybridgetest.Reply{Body: []byte(`{"version":"word-units-v1"}`)}
	}, pybridge.Options{Token: "t0k3n"})
	reply, err := link.Do(context.Background(), pybridge.Call{Method: "POST", Path: "/word/parse?budget=800", Body: []byte("docx")})
	if err != nil || string(reply) != `{"version":"word-units-v1"}` {
		t.Fatalf("reply %q: %v", reply, err)
	}
	if !link.Remote() || received.Method != "POST" || received.Path != "/word/parse" ||
		received.Query.Get("budget") != "800" || string(received.Body) != "docx" || received.Token != "Bearer t0k3n" {
		t.Fatalf("the request was not carried as given: %+v", received)
	}
}

func TestTheServiceFailuresKeepTheirCode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reply  pybridgetest.Reply
		code   string
		status int
		cause  error
	}{
		{"a rejected document", pybridgetest.Failure(422, "invalid_document", "not a PDF file", false), "invalid_document", 422, invalid},
		{"a busy service", pybridgetest.Failure(503, "busy", "docreader is busy", true), "busy", 503, pybridge.ErrUnavailable},
		{"an answer that is not an envelope", pybridgetest.Reply{Status: 500, Body: []byte("<html>oops</html>")}, "http_500", 500, pybridge.ErrUnavailable},
	} {
		link := remote(t, func(pybridgetest.Request) pybridgetest.Reply { return tc.reply }, pybridge.Options{})
		_, err := link.Do(context.Background(), pybridge.Call{Method: "POST", Path: "/word/parse", Body: []byte("docx")})
		var fault *pybridge.Fault
		if !errors.As(err, &fault) || fault.Code != tc.code || fault.Status != tc.status {
			t.Fatalf("%s: fault %+v, err %v", tc.name, fault, err)
		}
		if err := pybridge.Report(err, invalid); !errors.Is(err, tc.cause) {
			t.Fatalf("%s: reported as %v", tc.name, err)
		}
	}
}

func TestACallerThatGaveUpGetsItsOwnErrorBack(t *testing.T) {
	link := remote(t, func(pybridgetest.Request) pybridgetest.Reply { return pybridgetest.Reply{} }, pybridge.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := link.Do(ctx, pybridge.Call{Method: "GET", Path: "/info"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled caller saw %v", err)
	}

	slow := remote(t, func(pybridgetest.Request) pybridgetest.Reply {
		time.Sleep(time.Second)
		return pybridgetest.Reply{}
	}, pybridge.Options{Timeout: 50 * time.Millisecond})
	_, err := slow.Do(context.Background(), pybridge.Call{Method: "GET", Path: "/info"})
	var fault *pybridge.Fault
	if !errors.As(err, &fault) || fault.Code != "timeout" || !errors.Is(pybridge.Report(err, invalid), pybridge.ErrUnavailable) {
		t.Fatalf("a slow service saw %v", err)
	}
}

func TestCheckWaitsForTheServiceAndHandsOverItsInfo(t *testing.T) {
	link := remote(t, func(pybridgetest.Request) pybridgetest.Reply {
		return pybridgetest.Reply{Body: []byte(`{"service":"docreader-v1"}`)}
	}, pybridge.Options{})
	var service string
	err := link.Check(context.Background(), func(info []byte) error {
		service = string(info)
		return nil
	})
	if err != nil || service != `{"service":"docreader-v1"}` {
		t.Fatalf("check: %v, info handed over: %q", err, service)
	}
	if err := link.Check(context.Background(), func([]byte) error { return errors.New("another protocol") }); err == nil ||
		!strings.Contains(err.Error(), "another protocol") {
		t.Fatalf("the caller's verdict on /info is lost: %v", err)
	}
}

func TestCheckGivesUpWhenTheServiceNeverAnswers(t *testing.T) {
	service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply { return pybridgetest.Reply{} })
	service.SetHealthy(false)
	link, err := pybridge.Open("docreader", pybridge.Options{URL: service.URL, Timeout: time.Second, ReadyTimeout: 150 * time.Millisecond},
		pybridge.Local{}, exits)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	err = link.Check(context.Background(), func([]byte) error { return nil })
	if !errors.Is(err, pybridge.ErrUnavailable) || time.Since(started) > 5*time.Second {
		t.Fatalf("check against a service that stays down: %v after %s", err, time.Since(started))
	}
}

func TestTheCommandLineReadsStdinAndItsArguments(t *testing.T) {
	link := local(t, pybridge.Options{})
	if link.Remote() {
		t.Fatal("a link without a URL starts the package as a subprocess")
	}
	if err := link.Check(context.Background(), func([]byte) error { return errors.New("must not be called") }); err != nil {
		t.Fatalf("a subprocess has nothing to wait for: %v", err)
	}
	reply, err := link.Do(context.Background(), pybridge.Call{Method: "POST", Path: "/word/parse", Body: []byte("docx"),
		Args: []string{"word", "800"}})
	if err != nil || strings.TrimSpace(string(reply)) != `{"version":"word-units-v1","property_title":"budget=800","units":[]}` {
		t.Fatalf("reply %q: %v", reply, err)
	}
}

func TestTheCommandLineExitCodesBecomeTheSameFaults(t *testing.T) {
	link := local(t, pybridge.Options{})
	for _, tc := range []struct {
		mode, code, message string
		cause               error
	}{
		{pybridgetest.ModeInvalid, "invalid_document", "not a Word 97 file", invalid},
		{pybridgetest.ModeUnavailable, "dependency_unavailable", "pymupdf is not installed", pybridge.ErrUnavailable},
		{pybridgetest.ModeCrash, "internal_error", "exit status 4: boom", pybridge.ErrUnavailable},
	} {
		pybridgetest.SetMode(t, tc.mode)
		_, err := link.Do(context.Background(), pybridge.Call{Args: []string{"word", "800"}})
		var fault *pybridge.Fault
		if !errors.As(err, &fault) || fault.Code != tc.code || fault.Message != tc.message || fault.Status != 0 {
			t.Fatalf("%s: fault %+v, err %v", tc.mode, fault, err)
		}
		if err := pybridge.Report(err, invalid); !errors.Is(err, tc.cause) {
			t.Fatalf("%s: reported as %v", tc.mode, err)
		}
	}
}

func TestAnUnknownCommandAndAHungOneFail(t *testing.T) {
	link := local(t, pybridge.Options{})
	_, err := link.Do(context.Background(), pybridge.Call{Args: []string{"no-such-mode"}})
	var fault *pybridge.Fault
	if !errors.As(err, &fault) || fault.Code != "invalid_document" || !strings.Contains(fault.Message, "no-such-mode") {
		t.Fatalf("unknown mode: %+v %v", fault, err)
	}
	pybridgetest.SetMode(t, "hang")
	// The fake waits inside a program it starts itself, which outlives the kill: only the grace
	// period keeps the caller from waiting for that program.
	hung, err := pybridge.Open("docreader", pybridge.Options{Timeout: 300 * time.Millisecond},
		pybridge.Local{Python: pybridgetest.Python(t), Grace: 200 * time.Millisecond}, exits)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = hung.Do(context.Background(), pybridge.Call{Args: []string{"word", "800"}})
	fault = nil
	if !errors.As(err, &fault) || fault.Code != "timeout" || time.Since(started) > 5*time.Second {
		t.Fatalf("a hung command: %+v %v after %s", fault, err, time.Since(started))
	}
}

func TestAMissingModuleIsADependencyNotABadDocument(t *testing.T) {
	link := local(t, pybridge.Options{})
	pybridgetest.SetMode(t, "nomodule")
	_, err := link.Do(context.Background(), pybridge.Call{Args: []string{"word", "800"}})
	var fault *pybridge.Fault
	if !errors.As(err, &fault) || fault.Code != "dependency_unavailable" || !strings.Contains(fault.Message, "docreader") {
		t.Fatalf("missing module: %+v %v", fault, err)
	}
	if !errors.Is(pybridge.Report(err, invalid), pybridge.ErrUnavailable) {
		t.Fatalf("a missing module would be retried as if the document were fine: %v", err)
	}
}

func TestAMissingInterpreterIsAnUnavailableDependency(t *testing.T) {
	link, err := pybridge.Open("docreader", pybridge.Options{Timeout: time.Second},
		pybridge.Local{Python: t.TempDir() + "/no-such-python"}, exits)
	if err != nil {
		t.Fatal(err)
	}
	_, err = link.Do(context.Background(), pybridge.Call{Args: []string{"word", "800"}})
	var fault *pybridge.Fault
	if !errors.As(err, &fault) || fault.Code != "dependency_unavailable" || !errors.Is(pybridge.Report(err, invalid), pybridge.ErrUnavailable) {
		t.Fatalf("missing interpreter: %+v %v", fault, err)
	}
}

func TestABadURLIsRefusedWhenTheLinkOpens(t *testing.T) {
	if _, err := pybridge.Open("docreader", pybridge.Options{URL: "ftp://helper"}, pybridge.Local{}, exits); err == nil {
		t.Fatal("a URL without HTTP is accepted")
	}
}

func TestDecodeReadsAReplyOnlyInItsProtocolVersion(t *testing.T) {
	var out struct {
		Version string `json:"version"`
		Value   int    `json:"value"`
	}
	if err := pybridge.Decode([]byte(`{"version":"v1","value":7}`), "v1", &out); err != nil || out.Value != 7 {
		t.Fatalf("decode: %+v %v", out, err)
	}
	if err := pybridge.Decode([]byte(`{"version":"v2","value":7}`), "v1", &out); !errors.Is(err, pybridge.ErrUnavailable) || !strings.Contains(err.Error(), "v2") {
		t.Fatalf("a reply of another version is read: %v", err)
	}
	if err := pybridge.Decode([]byte("not json"), "v1", &out); !errors.Is(err, pybridge.ErrUnavailable) {
		t.Fatalf("a malformed reply is read: %v", err)
	}
}
