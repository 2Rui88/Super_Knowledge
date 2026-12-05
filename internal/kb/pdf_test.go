package kb

import (
	"strings"
	"testing"
)

func TestPDFWindowsAndSourcePage(t *testing.T) {
	text := strings.Repeat("甲", 512) + strings.Repeat("乙", 170)
	chunks := pdfPagePieces([]PDFBlock{{Kind: "text", Text: text, Box: [4]float64{1, 2, 3, 4}}}, 7, 512, 80)
	if len(chunks) != 2 || len([]rune(chunks[0].Body)) != 512 || chunks[1].Body != strings.Repeat("甲", 80)+strings.Repeat("乙", 170) || chunks[1].Location.Page != 7 {
		t.Fatalf("unexpected pieces: %+v", chunks)
	}
}
func TestPDFTableHeaderSurvivesSplit(t *testing.T) {
	row := "| " + strings.Repeat("数", 90) + " |"
	pieces := pdfPagePieces([]PDFBlock{{Kind: "table", Header: "| 金额 |\n| --- |", Rows: []string{row, row, row, row, row, row, row}}}, 2, 512, 80)
	if len(pieces) < 2 {
		t.Fatal("expected split table")
	}
	for _, p := range pieces {
		if !strings.HasPrefix(p.Body, "| 金额 |\n| --- |\n") || p.Location.Kind != "table" {
			t.Fatal(p)
		}
	}
}
