// Package docreader reads documents through the docreader, the Python parsing service: PDF
// pages, Word structure and Excel records. Without a configured service the same Python
// package is started as a subprocess for every call.
package docreader

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"superknowledge/internal/kb"
	"superknowledge/internal/pybridge"
)

// Protocol versions of each reply. A reply is read only when it carries the version this
// build expects, so the app and the docreader images have to be released together.
const (
	Service      = "docreader-v1" // the /info document
	PDFPages     = "pdf-pages-v1"
	WordUnits    = "word-units-v1"
	WordTable    = "word-table-v1"
	ExcelRecords = "excel-records-v1"
)

// exitCodes are what the command line returns: 1 for a bad document or request, 2 for a
// missing dependency. Anything else is an internal error.
var exitCodes = map[int]string{1: "invalid_document", 2: "dependency_unavailable"}

var errBadRequest = errors.New("invalid docreader request")

// Reader parses documents. It implements kb.WorkbookParser and kb.WordParser.
type Reader struct {
	link *pybridge.Link
	base string
}

// New returns a reader for the docreader service, or one that starts the Python package with
// the given interpreter and working directory when no service is configured.
func New(service pybridge.Options, local pybridge.Local) (*Reader, error) {
	link, err := pybridge.Open("docreader", service, local, exitCodes)
	if err != nil {
		return nil, err
	}
	return &Reader{link: link, base: service.URL}, nil
}

// Check waits until the service answers and speaks the protocol this build expects. It does
// nothing for a subprocess, whose problems show at the first call.
func (r *Reader) Check(ctx context.Context) error {
	return r.link.Check(ctx, func(info []byte) error {
		var document struct {
			Service string `json:"service"`
		}
		if err := json.Unmarshal(info, &document); err != nil || document.Service != Service {
			return fmt.Errorf("%w: the docreader at %s reports service %q, this build expects %q; release the two images together",
				pybridge.ErrUnavailable, r.base, document.Service, Service)
		}
		return nil
	})
}

// PDF

// ReadPDFPage reads one page of a PDF. The file reaches the service once, see handle; the
// pages after the first travel without it.
func (r *Reader) ReadPDFPage(ctx context.Context, content []byte, page int) (kb.PDFPage, error) {
	var out kb.PDFPage
	if err := checkPDF(content, page); err != nil {
		return out, err
	}
	reply, err := r.withDocument(ctx, content, pybridge.Call{Method: http.MethodGet,
		Path:  fmt.Sprintf("/documents/%s/pages/%d", handle(content), page),
		Stdin: content,
		Args:  []string{"pdf-page", strconv.Itoa(page)}})
	if err != nil {
		return out, pybridge.Report(err, kb.ErrInvalidPDF)
	}
	if err := pybridge.Decode(reply, PDFPages, &out); err != nil {
		return out, pybridge.Report(err, kb.ErrInvalidPDF)
	}
	return out, nil
}

// PreviewPDF renders one page as a JPEG with a region highlighted.
func (r *Reader) PreviewPDF(ctx context.Context, content []byte, location kb.PDFLocation) ([]byte, error) {
	if err := checkPDF(content, location.Page); err != nil {
		return nil, err
	}
	body, err := json.Marshal(location)
	if err != nil {
		return nil, err
	}
	// Over HTTP the service already holds the file and only needs the location; the command
	// line opens the file for every call, so it reads both.
	image, err := r.withDocument(ctx, content, pybridge.Call{Method: http.MethodPost,
		Path: "/documents/" + handle(content) + "/preview", Body: body, Stdin: content,
		Args: []string{"pdf-preview", string(body)}})
	return image, pybridge.Report(err, kb.ErrInvalidPDF)
}

// ReleasePDF tells the service to drop a document the caller has finished reading. A later
// read uploads it again. A subprocess holds nothing to release.
func (r *Reader) ReleasePDF(ctx context.Context, content []byte) error {
	if !r.link.Remote() {
		return nil
	}
	_, err := r.link.Do(ctx, pybridge.Call{Method: http.MethodDelete, Path: "/documents/" + handle(content)})
	return pybridge.Report(err, errBadRequest)
}

// withDocument performs a call on an open document. The service drops a document when its
// cache is full or idle; then the file is uploaded again and the call repeated once.
func (r *Reader) withDocument(ctx context.Context, content []byte, call pybridge.Call) ([]byte, error) {
	reply, err := r.link.Do(ctx, call)
	if err == nil || !missing(err) {
		return reply, err
	}
	if err := r.open(ctx, content); err != nil {
		return nil, err
	}
	return r.link.Do(ctx, call)
}

// missing reports the service's 404: it no longer holds the document.
func missing(err error) bool {
	var fault *pybridge.Fault
	return errors.As(err, &fault) && fault.Code == "unknown_document"
}

func (r *Reader) open(ctx context.Context, content []byte) error {
	reply, err := r.link.Do(ctx, pybridge.Call{Method: http.MethodPost, Path: "/documents", Body: content})
	if err != nil {
		return err
	}
	var opened struct {
		Handle string `json:"handle"`
		Pages  int    `json:"pages"`
	}
	if err := pybridge.Decode(reply, PDFPages, &opened); err != nil {
		return err
	}
	if opened.Handle != handle(content) {
		return fmt.Errorf("%w: the service returned handle %s for a document whose hash is %s",
			pybridge.ErrUnavailable, opened.Handle, handle(content))
	}
	return nil
}

// handle is the name of a PDF at the service: the hex SHA-256 of its bytes. A caller that
// holds the file knows the handle, so it never has to remember what the service has cached.
func handle(content []byte) string {
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}

func checkPDF(content []byte, page int) error {
	switch {
	case page < 1:
		return fmt.Errorf("%w: page numbers start at 1", kb.ErrInvalidPDF)
	case len(content) == 0 || !bytes.HasPrefix(content, []byte("%PDF-")):
		return fmt.Errorf("%w: not a PDF file", kb.ErrInvalidPDF)
	case len(content) > kb.MaxPDFBytes:
		return fmt.Errorf("%w: larger than %d MiB", kb.ErrInvalidPDF, kb.MaxPDFBytes>>20)
	}
	return nil
}

// Word

// ParseWord reads the structure of a DOCX. A legacy .doc is converted before it gets here;
// file.DOCX then holds the converted package and is what gets read.
func (r *Reader) ParseWord(ctx context.Context, file kb.WordFile, budget int) (kb.ParsedWord, error) {
	var out kb.ParsedWord
	data := file.Content
	if len(file.DOCX) > 0 {
		data = file.DOCX
	}
	if len(data) == 0 || len(data) > kb.MaxWordBytes {
		return out, fmt.Errorf("%w: empty or larger than %d MiB", kb.ErrInvalidWord, kb.MaxWordBytes>>20)
	}
	budget = max(1, budget)
	reply, err := r.link.Do(ctx, pybridge.Call{Method: http.MethodPost,
		Path: "/word/parse?budget=" + strconv.Itoa(budget), Body: data,
		Args: []string{"word", strconv.Itoa(budget)}})
	if err != nil {
		return out, pybridge.Report(err, kb.ErrInvalidWord)
	}
	if err := pybridge.Decode(reply, WordUnits, &out); err != nil {
		return out, pybridge.Report(err, kb.ErrInvalidWord)
	}
	return out, nil
}

// ParseWordTable returns the structure of one table of a DOCX, for citation look-back.
func (r *Reader) ParseWordTable(ctx context.Context, docx []byte, table int) (kb.WordTable, error) {
	var out struct{ kb.WordTable }
	if table < 1 || len(docx) == 0 || len(docx) > kb.MaxWordBytes {
		return out.WordTable, fmt.Errorf("%w: empty document, oversized document or bad table number", kb.ErrInvalidWord)
	}
	reply, err := r.link.Do(ctx, pybridge.Call{Method: http.MethodPost,
		Path: "/word/tables/" + strconv.Itoa(table), Body: docx,
		Args: []string{"word-table", strconv.Itoa(table)}})
	if err == nil {
		err = pybridge.Decode(reply, WordTable, &out)
	}
	return out.WordTable, pybridge.Report(err, kb.ErrInvalidWord)
}

// Excel

// Parse reads the records of an Excel workbook.
func (r *Reader) Parse(ctx context.Context, book kb.Workbook) ([]kb.ExcelRecord, error) {
	format := strings.ToLower(filepath.Ext(book.Filename))
	if !kb.IsExcel(book.Filename) || book.HeaderRow < 1 || len(book.Content) == 0 || len(book.Content) > kb.MaxWorkbookBytes {
		return nil, fmt.Errorf("%w: unsupported format, header row or size", kb.ErrInvalidWorkbook)
	}
	query := url.Values{"format": {format}, "header_row": {strconv.Itoa(book.HeaderRow)}}
	reply, err := r.link.Do(ctx, pybridge.Call{Method: http.MethodPost,
		Path: "/excel/parse?" + query.Encode(), Body: book.Content,
		Args: []string{format[1:], strconv.Itoa(book.HeaderRow)}})
	var out struct {
		Records []kb.ExcelRecord `json:"records"`
	}
	if err == nil {
		err = pybridge.Decode(reply, ExcelRecords, &out)
	}
	return out.Records, pybridge.Report(err, kb.ErrInvalidWorkbook)
}
