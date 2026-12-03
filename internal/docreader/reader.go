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
	data, err := r.run(ctx, book.Content, kb.ErrInvalidWorkbook, strings.ToLower(filepath.Ext(book.Filename)), fmt.Sprint(book.HeaderRow))
	if err != nil {
		return nil, err
	}
	var records []kb.ExcelRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("decode Python DocReader response: %w", err)
	}
	return records, nil
}

func (r Reader) ParseWord(ctx context.Context, file kb.WordFile, budget int) (kb.ParsedWord, []byte, error) {
	var parsed kb.ParsedWord
	data, err := r.run(ctx, file.Content, kb.ErrInvalidWord, "word", fmt.Sprint(budget))
	if err != nil {
		return parsed, nil, err
	}
	manifest, docx, _ := bytes.Cut(data, []byte{'\n'})
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		return parsed, nil, fmt.Errorf("decode Word manifest: %w", err)
	}
	return parsed, docx, nil
}

func (r Reader) ParseWordTable(ctx context.Context, data []byte, table int) (kb.WordTable, error) {
	var out kb.WordTable
	response, err := r.run(ctx, data, kb.ErrInvalidWord, "word-table", fmt.Sprint(table))
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(response, &out)
	return out, err
}

func (r Reader) run(ctx context.Context, content []byte, invalid error, args ...string) ([]byte, error) {
	python := os.Getenv("SK_DOCREADER_PYTHON")
	if python == "" {
		python = "python"
	}
	cmd := exec.CommandContext(ctx, python, append([]string{"-B", "-m", "docreader"}, args...)...)
	cmd.Dir = r.Dir
	if cmd.Dir == "" {
		cmd.Dir = os.Getenv("SK_DOCREADER_DIR")
	}
	cmd.Stdin = bytes.NewReader(content)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil, fmt.Errorf("%w: %s", invalid, strings.TrimSpace(stderr.String()))
		}
		if invalid == kb.ErrInvalidWord && (errors.As(err, &exit) && exit.ExitCode() == 2 || errors.Is(err, exec.ErrNotFound)) {
			return nil, fmt.Errorf("%w: %s", kb.ErrWordUnavailable, strings.TrimSpace(stderr.String()))
		}
		return nil, fmt.Errorf("run Python DocReader: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return data, nil
}
