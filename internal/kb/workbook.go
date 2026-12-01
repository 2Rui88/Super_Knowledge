package kb

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

const MaxWorkbookBytes = 16 << 20

var (
	ErrInvalidWorkbook = errors.New("invalid Excel workbook")
	ErrWorkbookIndexes = errors.New("Excel import requires keyword and vector indexes")
)

type Workbook struct {
	Filename  string
	Content   []byte
	HeaderRow int
}

type WorkbookParser interface {
	Parse(context.Context, Workbook) ([]ExcelRecord, error)
}

type ExcelRecord struct {
	Sheet  string       `json:"sheet"`
	Row    int          `json:"row"`
	Text   string       `json:"text"`
	Fields []ExcelField `json:"fields"`
}

type ExcelField struct {
	Column int    `json:"column"`
	Name   string `json:"name"`
	Value  string `json:"value"`
}

func IsExcel(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".xlsx" || ext == ".xls"
}

func (s Service) parseWorkbook(ctx context.Context, workbook Workbook) ([]ExcelRecord, error) {
	if s.DocReader == nil {
		return nil, errors.New("Python DocReader is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return s.DocReader.Parse(ctx, workbook)
}

func (s Service) Workbook(ctx context.Context, scope Scope, chunk Chunk) (Workbook, error) {
	if chunk.Sheet == "" {
		return Workbook{}, ErrForbidden
	}
	return s.Repository.Workbook(ctx, scope, chunk)
}

func (s Service) Worksheet(ctx context.Context, scope Scope, chunk Chunk) ([]ExcelRecord, error) {
	book, err := s.Workbook(ctx, scope, chunk)
	if err != nil {
		return nil, err
	}
	records, err := s.parseWorkbook(ctx, book)
	if err != nil {
		return nil, err
	}
	var rows []ExcelRecord
	for _, record := range records {
		if record.Sheet == chunk.Sheet && len(rows) < len(chunk.Rows) && record.Row == chunk.Rows[len(rows)] {
			rows = append(rows, record)
		}
	}
	if len(rows) != len(chunk.Rows) || len(rows) == 0 {
		return nil, ErrInvalidWorkbook
	}
	return rows, nil
}
