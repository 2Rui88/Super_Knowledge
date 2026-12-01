package kb

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcelChunksKeepRowsAndSplitLongFields(t *testing.T) {
	record := func(sheet string, row int, code, note string) ExcelRecord {
		return ExcelRecord{Sheet: sheet, Row: row, Text: fmt.Sprintf("订单号: %s, 备注: %s", code, note),
			Fields: []ExcelField{{1, "订单号", code}, {2, "备注", note}}}
	}
	longNote := strings.Repeat("说明", 90)
	rows := []ExcelRecord{
		record("7月", 2, "O001", "已支付"),
		record("7月", 4, "O002", "已发货"),
		record("7月", 5, "O003", longNote),
		record("8月", 2, "O004", "已发货"),
	}
	const budget = 55
	chunks := splitExcel(Document{ID: "book", Library: "orders"}, "v1", rows, budget)
	if len(chunks) < 4 || !reflect.DeepEqual(chunks[0].Rows, []int{2, 4}) ||
		chunks[0].Body != rows[0].Text+"\n"+rows[1].Text || chunks[len(chunks)-1].Sheet != "8月" {
		t.Fatalf("wrong worksheet or row boundaries: %+v", chunks)
	}
	var rebuilt strings.Builder
	for _, chunk := range chunks[1 : len(chunks)-1] {
		if chunk.Sheet != "7月" || !reflect.DeepEqual(chunk.Rows, []int{5}) || utf8.RuneCountInString(chunk.Body) > budget ||
			!reflect.DeepEqual(chunk.exactTerms, []string{"o003"}) {
			t.Fatalf("wrong long-row chunk: %+v", chunk)
		}
		value, ok := strings.CutPrefix(chunk.Body, "订单号: O003, 备注: ")
		if !ok {
			t.Fatalf("long-row chunk lost record identity: %q", chunk.Body)
		}
		rebuilt.WriteString(value)
	}
	if rebuilt.String() != longNote {
		t.Fatal("split long field changed its value")
	}
}
