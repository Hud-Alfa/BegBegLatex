package compile

import (
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
)

// SyncTeX lookup errors.
var (
	ErrNoSyncTeX = errors.New("no SyncTeX data; compile the project first")
	ErrNoMatch   = errors.New("no SyncTeX match")
)

// spPerBP converts TeX scaled points to PDF big points (1 bp = 72.27/72 pt = 65781.76 sp).
const spPerBP = 65781.76

// syncRecord is one node of the SyncTeX content: a box, or a point record (kern, glue, math,
// current position). Coordinates are PDF points from the top-left of the page; y is the
// baseline, so a box spans y-h .. y+d.
type syncRecord struct {
	kind       byte
	tag, line  int
	x, y       float64
	w, h, d    float64
	parent     int // index of the enclosing hbox on the same page, -1 if none
	pointLike  bool
	horizontal bool
}

func (r syncRecord) top() float64    { return r.y - r.h }
func (r syncRecord) bottom() float64 { return r.y + r.d }

type synctexData struct {
	inputs map[int]string
	pages  map[int][]syncRecord
}

// parseSynctexFile reads a .synctex or .synctex.gz file.
func parseSynctexFile(path string) (*synctexData, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, fmt.Errorf("synctex: %w", err)
		}
		defer gz.Close()
		r = gz
	}
	return parseSynctex(r)
}

// parseSynctex parses the SyncTeX format version 1 as written by pdfTeX, XeTeX and Tectonic.
func parseSynctex(r io.Reader) (*synctexData, error) {
	data := &synctexData{inputs: map[int]string{}, pages: map[int][]syncRecord{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	unit, mag := 1.0, 1000.0
	var xOff, yOff float64
	inContent := false
	page := 0
	var open []int // open boxes on the current page; -1 marks a vbox
	seenHeader := false

	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		if !seenHeader {
			if !strings.HasPrefix(line, "SyncTeX Version:") {
				return nil, errors.New("synctex: missing header")
			}
			seenHeader = true
			continue
		}
		if strings.HasPrefix(line, "Input:") {
			tagStr, name, ok := strings.Cut(line[len("Input:"):], ":")
			if tag, err := strconv.Atoi(tagStr); ok && err == nil && name != "" {
				data.inputs[tag] = name
			}
			continue
		}
		if !inContent {
			key, val, _ := strings.Cut(line, ":")
			f, _ := strconv.ParseFloat(strings.TrimSpace(val), 64)
			switch key {
			case "Unit":
				unit = f
			case "Magnification":
				mag = f
			case "X Offset":
				xOff = f
			case "Y Offset":
				yOff = f
			case "Content":
				inContent = true
			}
			continue
		}
		if strings.HasPrefix(line, "Postamble:") {
			break
		}
		conv := func(v float64, off float64) float64 { return (v*unit + off) * mag / 1000 / spPerBP }
		switch line[0] {
		case '{':
			page, _ = strconv.Atoi(line[1:])
			open = open[:0]
			continue
		case '}':
			page = 0
			continue
		case ']', ')':
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
			continue
		case '[', '(', 'h', 'v', 'k', 'g', '$', 'x':
		default:
			continue
		}
		if page == 0 {
			continue
		}
		rec, ok := parseRecord(line)
		if !ok {
			// Keep the box stack balanced even when a record does not parse.
			if line[0] == '[' || line[0] == '(' {
				open = append(open, -1)
			}
			continue
		}
		rec.x, rec.y = conv(rec.x, xOff), conv(rec.y, yOff)
		rec.w, rec.h, rec.d = conv(rec.w, 0), conv(rec.h, 0), conv(rec.d, 0)
		rec.parent = -1
		for i := len(open) - 1; i >= 0; i-- {
			if open[i] >= 0 {
				rec.parent = open[i]
				break
			}
		}
		recs := data.pages[page]
		idx := len(recs)
		data.pages[page] = append(recs, rec)
		switch rec.kind {
		case '(':
			open = append(open, idx)
		case '[':
			open = append(open, -1)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("synctex: %w", err)
	}
	if !seenHeader {
		return nil, errors.New("synctex: empty file")
	}
	return data, nil
}

// parseRecord reads "K tag,line[,col]:x,y[:W[,H,D]]" (K is the record kind character).
func parseRecord(line string) (syncRecord, bool) {
	rec := syncRecord{kind: line[0]}
	parts := strings.Split(line[1:], ":")
	if len(parts) < 2 {
		return rec, false
	}
	tl := strings.Split(parts[0], ",")
	xy := strings.Split(parts[1], ",")
	if len(tl) < 2 || len(xy) != 2 {
		return rec, false
	}
	var err error
	if rec.tag, err = strconv.Atoi(tl[0]); err != nil {
		return rec, false
	}
	if rec.line, err = strconv.Atoi(tl[1]); err != nil {
		return rec, false
	}
	if rec.x, err = strconv.ParseFloat(xy[0], 64); err != nil {
		return rec, false
	}
	if rec.y, err = strconv.ParseFloat(xy[1], 64); err != nil {
		return rec, false
	}
	if len(parts) > 2 {
		dims := strings.Split(parts[2], ",")
		vals := make([]float64, len(dims))
		for i, s := range dims {
			if vals[i], err = strconv.ParseFloat(s, 64); err != nil {
				return rec, false
			}
		}
		if len(vals) > 0 {
			rec.w = vals[0]
		}
		if len(vals) == 3 {
			rec.h, rec.d = vals[1], vals[2]
		}
	}
	rec.horizontal = rec.kind == '(' || rec.kind == 'h'
	rec.pointLike = !rec.horizontal && rec.kind != '[' && rec.kind != 'v'
	return rec, true
}

// forward finds where line of the file with one of tags was typeset. When no node carries
// that exact line, the nearest line of the same file is used, preferring the following one.
func (s *synctexData) forward(tags map[int]bool, line int) (SyncBox, bool) {
	best, bestDist := -1, math.MaxInt
	for _, recs := range s.pages {
		for _, r := range recs {
			if !tags[r.tag] || r.line <= 0 {
				continue
			}
			d := r.line - line
			if d < 0 {
				d = -d*2 + 1 // a later line beats an earlier one at the same distance
			} else {
				d *= 2
			}
			if d < bestDist {
				best, bestDist = r.line, d
			}
		}
	}
	if best < 0 {
		return SyncBox{}, false
	}

	page := 0
	for p, recs := range s.pages {
		if page != 0 && p >= page {
			continue
		}
		for _, r := range recs {
			if tags[r.tag] && r.line == best {
				page = p
				break
			}
		}
	}
	recs := s.pages[page]
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	grow := func(x0, y0, x1, y1 float64) {
		minX, minY = math.Min(minX, x0), math.Min(minY, y0)
		maxX, maxY = math.Max(maxX, x1), math.Max(maxY, y1)
	}
	// Paragraph lines are boxes tagged with the line that ended the paragraph; the source
	// line itself is carried by the glyph, glue and kern records inside them. So the box is
	// the extent of every record of the line, each as tall as its enclosing line.
	for _, r := range recs {
		// Kerns are spacing, such as the fill at the end of a paragraph.
		if !tags[r.tag] || r.line != best || r.kind == 'k' {
			continue
		}
		if r.horizontal && r.w > 0 {
			grow(r.x, r.top(), r.x+r.w, r.bottom())
			continue
		}
		top, bottom := r.y, r.y
		if r.parent >= 0 {
			top, bottom = recs[r.parent].top(), recs[r.parent].bottom()
		}
		grow(r.x, top, r.x+r.w, bottom)
	}
	if math.IsInf(minX, 1) {
		return SyncBox{}, false
	}
	return SyncBox{Page: page, X: minX, Y: minY, W: maxX - minX, H: maxY - minY}, true
}

// inverse finds the source position of the point (x, y) on page. Only records whose tag is
// in tags (files of the project) are considered.
func (s *synctexData) inverse(tags map[int]bool, page int, x, y float64) (tag, line int, ok bool) {
	recs := s.pages[page]
	// The smallest hbox containing the point is the typeset line under it.
	box := -1
	for i, r := range recs {
		if !r.horizontal || r.w <= 0 || !tags[r.tag] {
			continue
		}
		if x >= r.x && x <= r.x+r.w && y >= r.top() && y <= r.bottom() {
			if box < 0 || r.w*(r.h+r.d) < recs[box].w*(recs[box].h+recs[box].d) {
				box = i
			}
		}
	}
	if box < 0 {
		// Between lines or in a margin: the nearest hbox.
		bestDist := math.Inf(1)
		for i, r := range recs {
			if !r.horizontal || r.w <= 0 || !tags[r.tag] {
				continue
			}
			dy := math.Max(0, math.Max(r.top()-y, y-r.bottom()))
			dx := math.Max(0, math.Max(r.x-x, x-(r.x+r.w)))
			if d := dy*4 + dx; d < bestDist {
				box, bestDist = i, d
			}
		}
	}
	if box < 0 {
		return 0, 0, false
	}
	// The box's own line is where its paragraph ended; the records inside it carry the real
	// source lines. Take the nearest one to the left of the point, else the nearest one.
	// Records sharing the box's line (indent, final fill) are used only when there are no others.
	own := recs[box].line
	hasOther := false
	for _, r := range recs {
		if r.parent == box && tags[r.tag] && r.line > 0 && r.line != own && r.kind != 'k' {
			hasOther = true
			break
		}
	}
	left, any := -1, -1
	leftDx, anyDx := math.Inf(1), math.Inf(1)
	for i, r := range recs {
		if r.parent != box || !tags[r.tag] || r.line <= 0 || r.kind == 'k' || hasOther && r.line == own {
			continue
		}
		dx := x - r.x
		if dx >= 0 && dx < leftDx {
			left, leftDx = i, dx
		}
		if math.Abs(dx) < anyDx {
			any, anyDx = i, math.Abs(dx)
		}
	}
	best := box
	switch {
	case left >= 0:
		best = left
	case any >= 0:
		best = any
	}
	return recs[best].tag, recs[best].line, true
}
