package kb

import (
	"math"
	"testing"
)

func TestRRFUsesBestRankPerChunk(t *testing.T) {
	vector := []Candidate{{ChunkID: "b", Kind: "vector"}, {ChunkID: "a", Kind: "vector"}, {ChunkID: "a", Kind: "vector"}}
	keyword := []Candidate{{ChunkID: "c", Kind: "keyword"}, {ChunkID: "d", Kind: "keyword"}, {ChunkID: "a", Kind: "keyword"}}
	hits := fuse(vector, keyword, Settings{RRFConstant: 60, VectorWeight: 0.7, KeywordWeight: 0.3})
	if len(hits) != 4 || hits[0].ChunkID != "a" || hits[0].Kind != "vector" || math.Abs(hits[0].Score-0.9791859) > 0.0001 {
		t.Fatalf("unexpected fused ranking: %+v", hits)
	}
}

func TestMMRReducesNearDuplicatePassages(t *testing.T) {
	hits := []Hit{
		{Chunk: Chunk{ID: "a", Ordinal: 1, Body: "alpha bravo charlie delta echo"}, Score: 1},
		{Chunk: Chunk{ID: "b", Ordinal: 2, Body: "alpha bravo charlie delta fox"}, Score: .99},
		{Chunk: Chunk{ID: "c", Ordinal: 3, Body: "hotel india juliet"}, Score: .90},
	}
	selected := selectMMR(hits, 2, 0.7)
	if len(selected) != 2 || selected[0].ID != "a" || selected[1].ID != "c" {
		t.Fatalf("unexpected diversity selection: %+v", selected)
	}
}

func TestChunkerKeepsSourceOrderAndFence(t *testing.T) {
	chunks := splitMarkdown(Document{Library: "demo", ID: "doc", Title: "F", Markdown: "# Guide\n\n## Detail\n\nA.\n\nB.\n\n~~~txt\n# literal\n~~~\n"}, "v", 800)
	if len(chunks) != 3 || chunks[0].StartLine != 5 || chunks[1].StartLine != 7 || chunks[2].StartLine != 9 ||
		chunks[0].Section != "Guide / Detail" || chunks[2].Body != "~~~txt\n# literal\n~~~" {
		t.Fatalf("unexpected chunks: %+v", chunks)
	}
}
