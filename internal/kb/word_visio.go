package kb

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"path"
	"strconv"
	"strings"
)

type WordFlow struct {
	Figure int        `json:"figure_id"`
	Status string     `json:"status"`
	Part   string     `json:"part,omitempty"`
	Reason string     `json:"reason,omitempty"`
	Nodes  []FlowNode `json:"nodes,omitempty"`
	Edges  []FlowEdge `json:"edges,omitempty"`
	Lanes  []FlowLane `json:"lanes,omitempty"`
}

type FlowNode struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Lane     string `json:"lane,omitempty"`
	ShapeRef string `json:"vsdx_shape_ref"`
}

type FlowLane struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Order int    `json:"order"`
}

type FlowEdge struct {
	Source    string `json:"source"`
	Target    string `json:"target"`
	Condition string `json:"condition,omitempty"`
	IsDefault *bool  `json:"is_default"`
	Direction string `json:"direction_verified"`
}

type visioShape struct {
	ID       string         `xml:"ID,attr"`
	Name     string         `xml:"NameU,attr"`
	Master   string         `xml:"Master,attr"`
	Text     visioText      `xml:"Text"`
	Shapes   []visioShape   `xml:"Shapes>Shape"`
	Sections []visioSection `xml:"Section"`
	Cells    []visioCell    `xml:"Cell"`
}

type visioCell struct {
	Name    string `xml:"N,attr"`
	Value   string `xml:"V,attr"`
	Formula string `xml:"F,attr"`
}

type visioText string

func (t *visioText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var out strings.Builder
	depth := 1
	for depth > 0 {
		token, err := d.Token()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			out.Write(token)
		}
	}
	*t = visioText(strings.TrimSpace(out.String()))
	return nil
}

type visioSection struct {
	Name string `xml:"N,attr"`
	Rows []struct {
		Name  string      `xml:"N,attr"`
		Cells []visioCell `xml:"Cell"`
	} `xml:"Row"`
}

func (s visioShape) defaultBranch() *bool {
	for _, section := range s.Sections {
		if section.Name != "Property" {
			continue
		}
		for _, row := range section.Rows {
			if !strings.EqualFold(row.Name, "IsDefault") {
				continue
			}
			for _, cell := range row.Cells {
				if cell.Name != "Value" {
					continue
				}
				value := cell.Value
				if value == "" {
					value = cell.Formula
				}
				switch strings.ToLower(strings.Trim(value, "\"")) {
				case "1", "true":
					flag := true
					return &flag
				case "0", "false":
					flag := false
					return &flag
				}
			}
		}
	}
	return nil
}

func (s visioShape) number(name string) (float64, bool) {
	for _, cell := range s.Cells {
		if cell.Name == name {
			val, err := strconv.ParseFloat(cell.Value, 64)
			return val, err == nil
		}
	}
	return 0, false
}

type visioPage struct {
	Shapes   []visioShape `xml:"Shapes>Shape"`
	Connects []struct {
		Line     string `xml:"FromSheet,attr"`
		Endpoint string `xml:"FromCell,attr"`
		Node     string `xml:"ToSheet,attr"`
	} `xml:"Connects>Connect"`
}

func extractWordFlow(pkg *zip.Reader, figure WordFigure) WordFlow {
	flow := WordFlow{Figure: figure.ID, Part: figure.Part, Status: "unavailable"}
	if !strings.EqualFold(path.Ext(figure.Part), ".vsdx") || !strings.HasPrefix(figure.Part, "word/") {
		flow.Reason = "no supported embedded VSDX source"
		return flow
	}
	data, err := readWordPart(pkg, figure.Part, MaxWordBytes)
	if err == nil {
		err = readVisioPackage(data, &flow)
	}
	if err != nil {
		flow.Status, flow.Reason = "failed", err.Error()
		flow.Nodes, flow.Edges, flow.Lanes = nil, nil, nil
		return flow
	}
	flow.Status = "parsed"
	return flow
}

func readVisioPackage(data []byte, flow *WordFlow) error {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	var size uint64
	if len(archive.File) > 10000 {
		return fmt.Errorf("Visio package has too many entries")
	}
	for _, file := range archive.File {
		if file.UncompressedSize64 > 128<<20-size {
			return fmt.Errorf("Visio package exceeds size limit")
		}
		size += file.UncompressedSize64
	}
	masters := map[string]string{}
	if manifest, err := readWordPart(archive, "visio/masters/masters.xml", 4<<20); err == nil {
		var list struct {
			Masters []struct {
				ID   string `xml:"ID,attr"`
				Name string `xml:"NameU,attr"`
			} `xml:"Master"`
		}
		if err := xml.Unmarshal(manifest, &list); err != nil {
			return err
		}
		for _, master := range list.Masters {
			masters[master.ID] = master.Name
		}
	}
	for _, file := range archive.File {
		name := file.Name
		if path.Dir(name) != "visio/pages" || !strings.HasPrefix(path.Base(name), "page") ||
			name == "visio/pages/pages.xml" || path.Ext(name) != ".xml" {
			continue
		}
		content, err := readWordPart(archive, name, 16<<20)
		if err != nil {
			return err
		}
		var page visioPage
		if err := xml.Unmarshal(content, &page); err != nil {
			return err
		}
		if err := addVisioPage(flow, strings.TrimSuffix(path.Base(name), ".xml"), page, masters); err != nil {
			return err
		}
	}
	if len(flow.Nodes) == 0 {
		return fmt.Errorf("no readable Visio nodes")
	}
	return nil
}

func addVisioPage(flow *WordFlow, pageID string, page visioPage, masters map[string]string) error {
	ref := func(id string) string { return pageID + ":" + id }
	type ends struct{ source, target string }
	lines := map[string]ends{}
	var order []string
	for _, record := range page.Connects {
		end, exists := lines[record.Line]
		if !exists {
			order = append(order, record.Line)
		}
		switch record.Endpoint {
		case "BeginX", "BeginY":
			if end.source != "" && end.source != record.Node {
				return fmt.Errorf("conflicting Visio source endpoint")
			}
			end.source = record.Node
		case "EndX", "EndY":
			if end.target != "" && end.target != record.Node {
				return fmt.Errorf("conflicting Visio target endpoint")
			}
			end.target = record.Node
		}
		lines[record.Line] = end
	}
	shapes := map[string]visioShape{}
	nodeTypes := map[string]string{}
	in, out := map[string]int{}, map[string]int{}
	for _, edge := range lines {
		in[edge.target]++
		out[edge.source]++
	}
	type laneRect struct {
		name                     string
		left, right, bottom, top float64
	}
	var rectangles []laneRect
	isLane := func(name string) bool { return strings.Contains(name, "swimlane") || strings.Contains(name, "泳道") }
	for _, shape := range page.Shapes {
		if !isLane(strings.ToLower(shape.Name+" "+masters[shape.Master])) || shape.Text == "" {
			continue
		}
		x, xOK := shape.number("PinX")
		y, yOK := shape.number("PinY")
		width, wOK := shape.number("Width")
		height, hOK := shape.number("Height")
		angle, _ := shape.number("Angle")
		if xOK && yOK && wOK && hOK && angle == 0 && width > 0 && height > 0 {
			localX, ok := shape.number("LocPinX")
			if !ok {
				localX = width / 2
			}
			localY, ok := shape.number("LocPinY")
			if !ok {
				localY = height / 2
			}
			rectangles = append(rectangles, laneRect{string(shape.Text), x - localX, x - localX + width, y - localY, y - localY + height})
		}
	}
	var walk func([]visioShape, string, int) error
	walk = func(list []visioShape, lane string, depth int) error {
		if depth > 64 {
			return fmt.Errorf("Visio shape nesting exceeds limit")
		}
		for _, shape := range list {
			if shape.ID == "" {
				continue
			}
			if _, seen := shapes[shape.ID]; seen {
				return fmt.Errorf("duplicate Visio shape ID")
			}
			shapes[shape.ID] = shape
			if _, connector := lines[shape.ID]; connector {
				continue
			}
			name := strings.ToLower(shape.Name + " " + masters[shape.Master])
			text := string(shape.Text)
			nextLane := lane
			if lane == "" && depth == 0 && !isLane(name) {
				x, xOK := shape.number("PinX")
				y, yOK := shape.number("PinY")
				if xOK && yOK {
					var matches []string
					for _, rect := range rectangles {
						if x >= rect.left && x <= rect.right && y >= rect.bottom && y <= rect.top {
							matches = append(matches, rect.name)
						}
					}
					if len(matches) == 1 {
						nextLane = matches[0]
					}
				}
			}
			kind := "unknown"
			switch {
			case isLane(name):
				if text != "" {
					nextLane = text
					flow.Lanes = append(flow.Lanes, FlowLane{ID: ref(shape.ID), Name: text, Order: len(flow.Lanes) + 1})
				}
			case strings.Contains(name, "gateway") || strings.Contains(name, "decision") || strings.Contains(name, "判定"):
				kind = "exclusiveGateway"
			case strings.Contains(name, "terminator") || strings.Contains(name, "start") || strings.Contains(name, "end") || strings.Contains(name, "开始") || strings.Contains(name, "结束"):
				if in[shape.ID] == 0 && out[shape.ID] > 0 {
					kind = "startEvent"
				}
				if out[shape.ID] == 0 && in[shape.ID] > 0 {
					kind = "endEvent"
				}
			case strings.Contains(name, "process") || strings.Contains(name, "流程") || strings.Contains(name, "task"):
				kind = "task"
			}
			if !isLane(name) && (kind != "unknown" || text != "" || in[shape.ID]+out[shape.ID] > 0) {
				if text == "" {
					text = strings.TrimSpace(shape.Name)
					if text == "" {
						text = ref(shape.ID)
					}
				}
				flow.Nodes = append(flow.Nodes, FlowNode{ID: ref(shape.ID), Name: text, Type: kind, Lane: nextLane, ShapeRef: ref(shape.ID)})
				nodeTypes[shape.ID] = kind
			}
			if err := walk(shape.Shapes, nextLane, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(page.Shapes, "", 0); err != nil {
		return err
	}
	for _, id := range order {
		end := lines[id]
		line, exists := shapes[id]
		if !exists || nodeTypes[end.source] == "" || nodeTypes[end.target] == "" {
			return fmt.Errorf("Visio connection %s has unresolved endpoints", ref(id))
		}
		condition, defaultBranch := string(line.Text), line.defaultBranch()
		if nodeTypes[end.source] == "exclusiveGateway" && condition == "" && (defaultBranch == nil || !*defaultBranch) {
			return fmt.Errorf("Visio gateway %s has an unlabeled branch", ref(end.source))
		}
		flow.Edges = append(flow.Edges, FlowEdge{Source: ref(end.source), Target: ref(end.target), Condition: condition,
			IsDefault: defaultBranch, Direction: "xml"})
	}
	return nil
}
