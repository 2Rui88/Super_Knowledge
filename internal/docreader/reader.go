package docreader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"superknowledge/internal/kb"
)

type Reader struct {
	// Dir is the parent directory of the Python docreader package.
	Dir string
}

func (r Reader) Parse(ctx context.Context, book kb.Workbook) ([]kb.ExcelRecord, error) {
	python := os.Getenv("SK_DOCREADER_PYTHON")
	if python == "" {
		python = "python"
	}
	cmd := exec.CommandContext(ctx, python, "-B", "-m", "docreader",
		strings.ToLower(filepath.Ext(book.Filename)), fmt.Sprint(book.HeaderRow))
	cmd.Dir = r.Dir
	if cmd.Dir == "" {
		cmd.Dir = os.Getenv("SK_DOCREADER_DIR")
	}
	cmd.Stdin = bytes.NewReader(book.Content)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil, fmt.Errorf("%w: %s", kb.ErrInvalidWorkbook, strings.TrimSpace(stderr.String()))
		}
		return nil, fmt.Errorf("run Python DocReader: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var records []kb.ExcelRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("decode Python DocReader response: %w", err)
	}
	return records, nil
}
