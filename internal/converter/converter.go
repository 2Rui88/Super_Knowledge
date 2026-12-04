// Package converter turns legacy Word documents (.doc) into DOCX through the converter, a
// small Python service around LibreOffice. Without a configured service the same Python
// package is started as a subprocess for every call.
package converter

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"superknowledge/internal/kb"
	"superknowledge/internal/pybridge"
)

// Service is what the converter's /info document names.
const Service = "converter-v1"

// exitCodes are what the command line returns: 1 for a document that is not a readable Word 97
// file, 2 for a missing dependency, 3 for a failed conversion.
var exitCodes = map[int]string{1: "invalid_document", 2: "dependency_unavailable", 3: "conversion_failed"}

// Converter converts legacy Word documents.
type Converter struct {
	link *pybridge.Link
	base string
}

// New returns a converter for the configured service, or one that starts the Python package
// with the given interpreter and working directory when no service is configured.
func New(service pybridge.Options, local pybridge.Local) (*Converter, error) {
	link, err := pybridge.Open("converter", service, local, exitCodes)
	if err != nil {
		return nil, err
	}
	return &Converter{link: link, base: service.URL}, nil
}

// Check waits until the service answers and speaks the protocol this build expects. A service
// without LibreOffice still passes: it reports the reason in /info and fails each conversion.
func (c *Converter) Check(ctx context.Context) error {
	return c.link.Check(ctx, func(info []byte) error {
		var document struct {
			Service string `json:"service"`
		}
		if err := json.Unmarshal(info, &document); err != nil || document.Service != Service {
			return fmt.Errorf("%w: the converter at %s reports service %q, this build expects %q; release the two images together",
				pybridge.ErrUnavailable, c.base, document.Service, Service)
		}
		return nil
	})
}

// Convert returns the DOCX form of a legacy Word document.
//
// A document that is not a readable Word 97 file fails with kb.ErrInvalidWord and is never
// handed to LibreOffice. A conversion that timed out or failed is reported as unavailable,
// because the same file often converts on a second attempt.
func (c *Converter) Convert(ctx context.Context, doc []byte) ([]byte, error) {
	if len(doc) == 0 || len(doc) > kb.MaxWordBytes {
		return nil, fmt.Errorf("%w: empty or larger than %d MiB", kb.ErrInvalidWord, kb.MaxWordBytes>>20)
	}
	data, err := c.link.Do(ctx, pybridge.Call{Method: http.MethodPost, Path: "/convert", Body: doc})
	if err != nil {
		return nil, pybridge.Report(err, kb.ErrInvalidWord)
	}
	if err := isDOCX(data); err != nil {
		return nil, fmt.Errorf("%w: %v", pybridge.ErrUnavailable, err)
	}
	return data, nil
}

// isDOCX confirms that a reply holds a package with a Word document part.
func isDOCX(data []byte) error {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("the result is not a ZIP package: %v", err)
	}
	if part, err := archive.Open("word/document.xml"); err != nil {
		return errors.New("the result has no Word document part")
	} else {
		part.Close()
	}
	return nil
}
