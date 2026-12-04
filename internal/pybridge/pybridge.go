// Package pybridge reaches the Python helpers (docreader, converter) in one of two ways: as a
// resident service over HTTP, or by starting the same package as a one-shot subprocess.
//
// Both answer with the same JSON and report failures with the same codes, so a caller states
// each request once and the link carries it either way. Nothing here knows about documents.
package pybridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// maxReplyBytes bounds one reply. Files are limited to 32 MiB and their extracted text to
// 8 MiB, so a larger reply means something is wrong on the other side.
const maxReplyBytes = 64 << 20

// probeInterval is how often startup asks a service whether it is up.
const probeInterval = 500 * time.Millisecond

// ErrUnavailable means the helper could not be reached, was busy, or failed in a way a second
// attempt can fix. The same request is worth sending again later.
var ErrUnavailable = errors.New("helper service unavailable")

// Options locates a helper service. An empty URL keeps the work inside this process: the Python
// package is started as a subprocess for every call.
type Options struct {
	URL          string        `yaml:"url"`
	Timeout      time.Duration `yaml:"timeout"`       // longest wait for one call
	ReadyTimeout time.Duration `yaml:"ready_timeout"` // startup wait for the service to answer
	Token        string        `yaml:"-"`             // shared access token; empty sends none
}

// Local says how a subprocess is started.
type Local struct {
	Python string `yaml:"python"` // interpreter; "python" when empty
	Dir    string `yaml:"dir"`    // directory holding the Python packages; the working directory when empty
	// Grace is how much longer a subprocess may take than a service call. When the call's
	// time is up the package gets this long to stop what it started, such as a soffice
	// process, before its output is abandoned.
	Grace time.Duration `yaml:"grace"`
}

// Call is one request. The service receives Method, Path and Body; the command line receives
// Stdin followed by Args, and reads Body when Stdin is nil.
type Call struct {
	Method string
	Path   string
	Body   []byte
	Stdin  []byte
	Args   []string
}

// Fault is a failure the helper reported: an error code over HTTP, an exit code on the
// command line.
type Fault struct {
	Code    string
	Message string
	Status  int // HTTP status; 0 for the command line
}

func (f *Fault) Error() string { return f.Code + ": " + f.Message }

// Classify reports the fault as one of two errors: `invalid` when the request itself is wrong
// and would be rejected every time, ErrUnavailable when the helper could not do the work now.
func (f *Fault) Classify(invalid error) error {
	switch f.Code {
	case "invalid_document", "invalid_request", "too_large", "conversion_required":
		return fmt.Errorf("%w: %s", invalid, f.Message)
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, f)
}

// Report turns a failed call into `invalid` when the helper rejected the request, and into an
// ErrUnavailable error otherwise. A fault has no cause of its own until it is reported.
func Report(err, invalid error) error {
	var fault *Fault
	if errors.As(err, &fault) {
		return fault.Classify(invalid)
	}
	return err
}

// Decode parses a reply after checking that it speaks protocol `version`.
func Decode(reply []byte, version string, out any) error {
	var head struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(reply, &head); err != nil {
		return fmt.Errorf("%w: malformed reply: %v", ErrUnavailable, excerpt(reply))
	}
	if head.Version != version {
		return fmt.Errorf("%w: reply speaks protocol %q, this build expects %q; release the app and the helper together",
			ErrUnavailable, head.Version, version)
	}
	return json.Unmarshal(reply, out)
}

func excerpt(data []byte) string {
	if len(data) > 200 {
		data = data[:200]
	}
	return string(data)
}
