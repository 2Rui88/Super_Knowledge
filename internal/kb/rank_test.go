package kb

import (
	"math"
	"testing"
)

func TestRRFUsesBestRankPerChunk(t *testing.T) {
	vector := []candidate{{chunk: "b", kind: "vector"}, {chunk: "a", kind: "vector"}, {chunk: "a", kind: "vector"}}
	keyword := []candidate{{chunk: "c", kind: "keyword"}, {chunk: "d", kind: "keyword"}, {chunk: "a", kind: "keyword"}}
	hits := fuse(vector, keyword)
	if len(hits) != 4 || hits[0].chunk != "a" || hits[0].kind != "vector" || math.Abs(hits[0].score-0.9791859) > 0.0001 {
		t.Fatalf("unexpected fused ranking: %+v", hits)
	}
}

func TestMMRReducesNearDuplicatePassages(t *testing.T) {
	hits := []Hit{
		{Chunk: Chunk{ID: "a", Ordinal: 1, Body: "alpha bravo charlie delta echo"}, Score: 1},
		{Chunk: Chunk{ID: "b", Ordinal: 2, Body: "alpha bravo charlie delta fox"}, Score: .99},
		{Chunk: Chunk{ID: "c", Ordinal: 3, Body: "hotel india juliet"}, Score: .90},
	}
	selected := selectMMR(hits, 2)
	if len(selected) != 2 || selected[0].ID != "a" || selected[1].ID != "c" {
		t.Fatalf("unexpected diversity selection: %+v", selected)
	}
}

func TestChunkerKeepsSourceOrderAndFence(t *testing.T) {
	chunks := split(Document{Library: "demo", ID: "doc", Title: "F", Markdown: "# Guide\n\n## Detail\n\nA.\n\nB.\n\n~~~txt\n# literal\n~~~\n"}, "v")
	if len(chunks) != 3 || chunks[0].StartLine != 5 || chunks[1].StartLine != 7 || chunks[2].StartLine != 9 ||
		chunks[0].Section != "Guide / Detail" || chunks[2].Body != "~~~txt\n# literal\n~~~" {
		t.Fatalf("unexpected chunks: %+v", chunks)
	}
}
