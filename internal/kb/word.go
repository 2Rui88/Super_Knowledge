package kb

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"path"
	"strings"
)

const MaxWordBytes = 32 << 20
const maxImageBytes = 8 << 20

var (
	ErrInvalidWord     = errors.New("invalid Word document")
	ErrWordUnavailable = errors.New("Word dependency unavailable")
)

type WordFile struct {
	Filename string
	Content  []byte
	DOCX     []byte
	Figures  []WordFigure
	Warnings []string
	Flows    []WordFlow
}

type WordFigure struct {
	ID           int       `json:"index"`
	Block        int       `json:"block"`
	Section      []string  `json:"section_path"`
	Kind         string    `json:"kind"`
	Program      string    `json:"prog_id,omitempty"`
	Part         string    `json:"part,omitempty"`
	Preview      string    `json:"preview,omitempty"`
	Caption      string    `json:"caption,omitempty"`
	CaptionBlock int       `json:"caption_block,omitempty"`
	Table        int       `json:"table_id,omitempty"`
	Row          int       `json:"row_start,omitempty"`
	Status       string    `json:"status,omitempty"`
	Position     int       `json:"position,omitempty"`
	VisioFormat  string    `json:"visio_format,omitempty"`
	LegacyFlow   *WordFlow `json:"legacy_flow,omitempty"`
	PreviewPNG   []byte    `json:"preview_png,omitempty"`
	// OriginalRegions maps source shape IDs to fractional left, top, right, bottom coordinates.
	OriginalRegions map[string][4]float64   `json:"preview_regions,omitempty"`
	OriginalRoutes  map[string][][2]float64 `json:"preview_routes,omitempty"`
}

type WordUnit struct {
	Type     string   `json:"type"`
	Text     string   `json:"text"`
	Block    int      `json:"block"`
	Section  []string `json:"section_path"`
	Role     string   `json:"role,omitempty"`
	Table    int      `json:"table_id,omitempty"`
	Figure   int      `json:"figure_id,omitempty"`
	Caption  string   `json:"caption,omitempty"`
	RowStart int      `json:"row_start,omitempty"`
	RowEnd   int      `json:"row_end,omitempty"`
	Rows     [][2]int `json:"row_ranges,omitempty"`
	Position int      `json:"position,omitempty"`
	Level    int      `json:"level,omitempty"`
	// NodeSpans locate the flow node lines inside Text, offset in Unicode code points of the assembled Markdown.
	NodeSpans []FlowNodeSpan `json:"-"`
	FlowEdges []FlowEdgeRef  `json:"-"`
}

type WordTextSource struct {
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Prefix string `json:"prefix,omitempty"`
	WordUnit
}

// FlowNodeRef ties a chunk to one node of a rendered flow diagram.
type FlowNodeRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type WordChunkMeta struct {
	Type    string           `json:"type"`
	Section []string         `json:"section_path,omitempty"`
	Table   int              `json:"table_id,omitempty"`
	Figure  int              `json:"figure_id,omitempty"`
	Rows    [][2]int         `json:"row_ranges,omitempty"`
	Nodes   []FlowNodeRef    `json:"nodes,omitempty"`
	Edges   []FlowEdgeRef    `json:"edges,omitempty"`
	Sources []WordTextSource `json:"sources,omitempty"`
}

type ParsedWord struct {
	Version       string     `json:"version"`
	Title         string     `json:"title"`
	PropertyTitle string     `json:"property_title"`
	Units         []WordUnit `json:"units"`
	Tables        []struct {
		Block int `json:"block"`
	} `json:"tables"`
	Figures  []WordFigure `json:"figures"`
	Warnings []string     `json:"warnings"`
}

type WordTable struct {
	ID         int          `json:"table_id"`
	HeaderRows int          `json:"n_header"`
	Cells      [][]WordCell `json:"cells"`
}

type WordCell struct {
	Text    string `json:"text"`
	RowSpan int    `json:"rowspan"`
	ColSpan int    `json:"colspan"`
}

type WordParser interface {
	// ParseWord reads the structure of a DOCX. file.DOCX, when set, is read instead of
	// file.Content: it holds the converted form of a legacy document.
	ParseWord(context.Context, WordFile, int) (ParsedWord, error)
	ParseWordTable(context.Context, []byte, int) (WordTable, error)
}

// WordConverter turns a legacy .doc into a DOCX package.
type WordConverter interface {
	Convert(context.Context, []byte) ([]byte, error)
}

type WordRepository interface {
	WordSource(context.Context, Scope, Chunk) (WordFile, error)
	WordTableChunks(context.Context, Scope, Chunk) ([]Chunk, error)
	WordFigureChunks(context.Context, Scope, Chunk) ([]Chunk, error)
}

type FigureInput struct {
	Content   []byte
	MediaType string
	Caption   string
	Section   []string
	Context   string
}

type FigureDescription struct {
	Description string `json:"description"`
	Summary     string `json:"summary"`
}

type FigureDescriber interface {
	DescribeFigure(context.Context, FigureInput) (FigureDescription, error)
}

func IsWord(filename string) bool {
	return strings.EqualFold(path.Ext(filename), ".doc") || strings.EqualFold(path.Ext(filename), ".docx")
}

// legacyWordHeader is the Office 97 container: every .doc starts with it. The format is told
// from these bytes rather than from the file name.
var legacyWordHeader = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// IsLegacyWord reports whether the bytes are a legacy .doc that has to be converted first.
func IsLegacyWord(content []byte) bool {
	return bytes.HasPrefix(content, legacyWordHeader)
}

func (f WordFile) parsedBytes() []byte {
	if len(f.DOCX) > 0 {
		return f.DOCX
	}
	return f.Content
}

func (s Service) prepareWord(ctx context.Context, doc Document) (Document, ParsedWord, error) {
	file := *doc.Word
	if !IsWord(file.Filename) || len(file.Content) == 0 || len(file.Content) > MaxWordBytes || len(doc.Questions) > 0 {
		return doc, ParsedWord{}, ErrInvalidWord
	}
	if s.WordParser == nil {
		return doc, ParsedWord{}, ErrWordUnavailable
	}
	if len(file.DOCX) == 0 && IsLegacyWord(file.Content) {
		return doc, ParsedWord{}, fmt.Errorf("%w: legacy Word input requires a converted DOCX", ErrWordUnavailable)
	}
	parseCtx, cancel := context.WithTimeout(ctx, s.Settings.WordParseTimeout)
	defer cancel()
	parsed, err := s.WordParser.ParseWord(parseCtx, file, max(1, s.Settings.ChunkRunes))
	if err != nil {
		return doc, ParsedWord{}, err
	}
	file.Figures, file.Warnings = parsed.Figures, parsed.Warnings
	doc.Word = &file
	if doc.Title == "" {
		for _, title := range []string{parsed.Title, parsed.PropertyTitle, file.Filename} {
			if strings.TrimSpace(title) != "" {
				doc.Title = title
				break
			}
		}
	}
	if len(file.Figures) == 0 {
		return doc, parsed, nil
	}
	pkg, err := zip.NewReader(bytes.NewReader(file.parsedBytes()), int64(len(file.parsedBytes())))
	if err != nil {
		return doc, ParsedWord{}, fmt.Errorf("%w: %v", ErrInvalidWord, err)
	}
	// A bounded document-level window keeps image enrichment from blocking imports indefinitely.
	imageCtx, stopImages := context.WithTimeout(ctx, s.Settings.WordImageBudget)
	defer stopImages()
	captions := map[int]WordFigure{}
	var imageUnits []WordUnit
	attempted := 0
	for i := range file.Figures {
		figure := &file.Figures[i]
		if err := ctx.Err(); err != nil {
			return doc, ParsedWord{}, err
		}
		if figure.Kind == "visio" {
			var flow WordFlow
			if figure.LegacyFlow != nil {
				flow = *figure.LegacyFlow
				flow.Figure, flow.Part = figure.ID, figure.Part
				figure.LegacyFlow = nil
			} else {
				flow = extractWordFlow(pkg, *figure)
			}
			text, spans, rendered := renderWordFlow(&flow)
			if rendered {
				figure.Status = "structured"
				imageUnits = append(imageUnits, WordUnit{Type: "image", Text: text, Block: figure.Block,
					Section: figure.Section, Figure: figure.ID, Table: figure.Table, RowStart: figure.Row,
					RowEnd: figure.Row, Position: figure.Position, Caption: figure.Caption, NodeSpans: spans,
					FlowEdges: visibleFlowEdges(flow, figure.OriginalRoutes)})
			} else {
				// A diagram without one readable node name is treated like a failed parse.
				if flow.Status == "parsed" {
					flow.Status, flow.Reason = "failed", "no readable Visio node text"
				}
				figure.Status = flow.Status
			}
			file.Flows = append(file.Flows, flow)
			if rendered {
				captions[figure.CaptionBlock] = *figure
				continue
			}
			if figure.VisioFormat == "vsd" {
				captions[figure.CaptionBlock] = *figure
				note := "旧版 Visio 流程图。连线关系未能确认。"
				if _, _, err := wordFigureImage(pkg, *figure); err == nil {
					figure.Status = "preview"
					note += "可打开引用查看原图。"
				}
				imageUnits = append(imageUnits, WordUnit{Type: "image",
					Text:  note,
					Block: figure.Block, Section: figure.Section, Figure: figure.ID, Table: figure.Table,
					RowStart: figure.Row, RowEnd: figure.Row, Position: figure.Position, Caption: figure.Caption})
				continue
			}
			// Without readable structure the preview takes the same vision fallback as plain images.
		} else if figure.Kind != "image" {
			continue
		} else {
			figure.Status = "unavailable"
		}
		captions[figure.CaptionBlock] = *figure
		if s.FigureDescriber == nil || attempted >= s.Settings.WordMaxImages || imageCtx.Err() != nil {
			continue
		}
		data, media, err := readWordImage(pkg, figure.Preview)
		if err != nil {
			continue
		}
		attempted++
		var surrounding string
		for _, unit := range parsed.Units {
			if unit.Block >= figure.Block-1 && unit.Block <= figure.Block+1 && unit.Type == "text" {
				surrounding += unit.Text + "\n"
				if len(surrounding) >= 4000 {
					break
				}
			}
		}
		figureCtx, cancel := context.WithTimeout(imageCtx, s.Settings.WordImageTimeout)
		description, err := s.FigureDescriber.DescribeFigure(figureCtx, FigureInput{
			Content: data, MediaType: media, Caption: figure.Caption, Section: figure.Section,
			Context: limitRunes(surrounding, 1500),
		})
		cancel()
		description.Description = strings.TrimSpace(description.Description)
		description.Summary = strings.TrimSpace(description.Summary)
		if err != nil || description.Description == "" || description.Summary == "" ||
			len([]rune(description.Description)) > 2400 || len([]rune(description.Summary)) > 600 {
			figure.Status = "failed"
			continue
		}
		figure.Status = "described"
		if figure.Kind == "visio" {
			figure.Status = "fallback"
		}
		captions[figure.CaptionBlock] = *figure
		parts := []string{description.Description}
		if description.Summary != description.Description {
			parts = append(parts, description.Summary)
		}
		text := strings.Join(nonempty(parts), "\n")
		imageUnits = append(imageUnits, WordUnit{Type: "image", Text: text, Block: figure.Block,
			Section: figure.Section, Figure: figure.ID, Table: figure.Table, RowStart: figure.Row,
			RowEnd: figure.Row, Position: figure.Position, Caption: figure.Caption})
	}
	if len(captions) > 0 {
		out := parsed.Units[:0]
		for _, unit := range parsed.Units {
			figure, bound := captions[unit.Block]
			if unit.Role == "figure_caption" && bound {
				// A figure that reached the index carries its caption in the section of every chunk.
				if figure.Status == "described" || figure.Status == "structured" || figure.Status == "fallback" ||
					figure.VisioFormat == "vsd" && figure.Kind == "visio" {
					continue
				}
				unit.Type, unit.Figure = "image", figure.ID
			}
			out = append(out, unit)
		}
		parsed.Units = out
	}
	parsed.Units = append(parsed.Units, imageUnits...)
	for _, figure := range file.Figures {
		if figure.Kind == "image" && figure.Status != "described" {
			file.Warnings = append(file.Warnings, fmt.Sprintf("图片 %d：%s", figure.ID, figure.Status))
			parsed.Units = append(parsed.Units, WordUnit{Type: "image_boundary", Block: figure.Block,
				Position: figure.Position, Table: figure.Table, RowStart: figure.Row})
		}
		if figure.Kind == "visio" && figure.Status != "structured" {
			warning := visioWarning(figure.Status)
			if figure.VisioFormat == "vsd" {
				warning = "旧版 Visio 连线结构不可用"
				if figure.Status == "preview" {
					warning += "，可查看原图"
				}
			}
			file.Warnings = append(file.Warnings, fmt.Sprintf("流程图 %d：%s", figure.ID, warning))
		}
	}
	return doc, parsed, nil
}

func visioWarning(status string) string {
	switch status {
	case "fallback":
		return "结构未解析，已改用视觉描述"
	case "failed":
		return "结构解析失败，未生成描述"
	default:
		return "没有可读的 .vsdx 源部件，未生成描述"
	}
}

func limitRunes(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(limit, len(runes))])
}

func readWordImage(pkg *zip.Reader, part string) ([]byte, string, error) {
	if !strings.HasPrefix(part, "word/") || path.Clean(part) != part {
		return nil, "", ErrInvalidWord
	}
	data, err := readWordPart(pkg, part, maxImageBytes)
	if err != nil {
		return nil, "", err
	}
	return decodeWordImage(data)
}

func wordFigureImage(pkg *zip.Reader, figure WordFigure) ([]byte, string, error) {
	if len(figure.PreviewPNG) > 0 {
		return decodeWordImage(figure.PreviewPNG)
	}
	return readWordImage(pkg, figure.Preview)
}

func decodeWordImage(data []byte) ([]byte, string, error) {
	media := http.DetectContentType(data)
	switch media {
	case "image/png", "image/jpeg", "image/gif":
		config, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width < 1 || config.Height < 1 ||
			int64(config.Width)*int64(config.Height) > 40_000_000 {
			return nil, "", ErrInvalidWord
		}
		return data, media, nil
	}
	return nil, "", ErrInvalidWord
}

func readWordPart(pkg *zip.Reader, part string, limit int64) ([]byte, error) {
	f, err := pkg.Open(part)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = ErrInvalidWord
	}
	return data, err
}

func (s Service) WordSource(ctx context.Context, scope Scope, chunk Chunk) (WordFile, error) {
	repo, ok := s.Repository.(WordRepository)
	if !ok || chunk.Word == nil {
		return WordFile{}, ErrForbidden
	}
	return repo.WordSource(ctx, scope, chunk)
}

func (s Service) WordTable(ctx context.Context, scope Scope, chunk Chunk) (WordTable, error) {
	if chunk.Word == nil || chunk.Word.Table <= 0 || chunk.Word.Figure != 0 || s.WordParser == nil {
		return WordTable{}, ErrForbidden
	}
	file, err := s.WordSource(ctx, scope, chunk)
	if err != nil {
		return WordTable{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, s.Settings.WordTableTimeout)
	defer cancel()
	return s.WordParser.ParseWordTable(callCtx, file.parsedBytes(), chunk.Word.Table)
}

func (s Service) WordPicture(ctx context.Context, scope Scope, chunk Chunk) (WordFigure, []byte, string, error) {
	if chunk.Word == nil || chunk.Word.Figure <= 0 {
		return WordFigure{}, nil, "", ErrForbidden
	}
	file, err := s.WordSource(ctx, scope, chunk)
	if err != nil {
		return WordFigure{}, nil, "", err
	}
	for _, figure := range file.Figures {
		if figure.ID != chunk.Word.Figure {
			continue
		}
		pkg, err := zip.NewReader(bytes.NewReader(file.parsedBytes()), int64(len(file.parsedBytes())))
		if err != nil {
			return figure, nil, "", ErrInvalidWord
		}
		data, media, err := wordFigureImage(pkg, figure)
		figure.PreviewPNG = nil
		return figure, data, media, err
	}
	return WordFigure{}, nil, "", ErrForbidden
}

func (s Service) ReadWordTable(ctx context.Context, scope Scope, id string) ([]Chunk, error) {
	repo, ok := s.Repository.(WordRepository)
	if !ok {
		return nil, ErrForbidden
	}
	focus, err := s.Repository.Chunk(ctx, scope, id, true)
	if err != nil {
		return nil, err
	}
	if focus.Word == nil || focus.Word.Table <= 0 || focus.Word.Figure != 0 {
		return nil, ErrForbidden
	}
	return repo.WordTableChunks(ctx, scope, focus)
}

// ReadWordFigure returns every current chunk of the figure a citation belongs to, like the table read.
func (s Service) ReadWordFigure(ctx context.Context, scope Scope, id string) ([]Chunk, error) {
	repo, ok := s.Repository.(WordRepository)
	if !ok {
		return nil, ErrForbidden
	}
	focus, err := s.Repository.Chunk(ctx, scope, id, true)
	if err != nil {
		return nil, err
	}
	if focus.Word == nil || focus.Word.Figure <= 0 {
		return nil, ErrForbidden
	}
	return repo.WordFigureChunks(ctx, scope, focus)
}

// WordFigureView returns a figure citation's record, whether its preview can be shown, and its parsed flow.
func (s Service) WordFigureView(ctx context.Context, scope Scope, chunk Chunk) (WordFigure, *WordFlow, bool, error) {
	if chunk.Word == nil || chunk.Word.Figure <= 0 {
		return WordFigure{}, nil, false, ErrForbidden
	}
	file, err := s.WordSource(ctx, scope, chunk)
	if err != nil {
		return WordFigure{}, nil, false, err
	}
	for _, figure := range file.Figures {
		if figure.ID != chunk.Word.Figure {
			continue
		}
		pkg, err := zip.NewReader(bytes.NewReader(file.parsedBytes()), int64(len(file.parsedBytes())))
		if err != nil {
			return figure, nil, false, ErrInvalidWord
		}
		_, _, imageErr := wordFigureImage(pkg, figure)
		figure.PreviewPNG = nil
		if imageErr == nil && figure.VisioFormat == "vsd" && len(figure.OriginalRegions) == 0 {
			if repo, ok := s.Repository.(interface {
				CompatibleWordRegions(context.Context, Scope, Chunk, int) (map[string][4]float64, error)
			}); ok {
				regions, err := repo.CompatibleWordRegions(ctx, scope, chunk, figure.ID)
				if err != nil {
					return figure, nil, false, err
				}
				figure.OriginalRegions = regions
			}
		}
		for i := range file.Flows {
			if file.Flows[i].Figure == figure.ID {
				return figure, &file.Flows[i], imageErr == nil, nil
			}
		}
		return figure, nil, imageErr == nil, nil
	}
	return WordFigure{}, nil, false, ErrForbidden
}
