package translate

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type printedGlyph struct {
	text           string
	x0, y0, x1, y1 float64
}

func pageGlyphs(root string, page int) []printedGlyph {
	raw, err := os.ReadFile(filepath.Join(root, "extract", fmt.Sprintf("page-%03d.chars.json", page)))
	if err != nil {
		return nil
	}
	var rows [][]any
	if json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	glyphs := make([]printedGlyph, 0, len(rows))
	for _, r := range rows {
		if len(r) != 5 {
			return nil
		}
		s, ok := r[0].(string)
		if !ok {
			return nil
		}
		var pos [4]float64
		for i := range pos {
			pos[i], ok = r[i+1].(float64)
			if !ok {
				return nil
			}
		}
		glyphs = append(glyphs, printedGlyph{s, pos[0], pos[1], pos[2], pos[3]})
	}
	return glyphs
}

func physicalLines(root string, page int) []string {
	lines := strings.Split(strings.TrimSpace(sourceText(root, page)), "\n")
	var out []string
	for i, line := range lines {
		if (i == 0 || i == len(lines)-1) && strings.TrimSpace(line) == strconv.Itoa(page) {
			continue
		}
		out = append(out, line)
	}
	return out
}

var publicationHeader = regexp.MustCompile(`^(?:published in\b|proceedings of\b|arxiv:|doi:|ieee transactions\b)`)

func edgeKey(line string, page int) string {
	s := strings.ToLower(strings.Join(strings.Fields(line), " "))
	num := strconv.Itoa(page)
	return regexp.MustCompile("^"+num+"[ |–—-]+|[ |–—-]+"+num+"$").ReplaceAllString(s, "")
}
func physicalEdge(lines []string, bottom bool) (int, bool) {
	count, index := 0, -1
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			count++
			if bottom || index < 0 {
				index = i
			}
		}
	}
	return index, count > 1
}
func boundarySource(root string, page int) string {
	lines := physicalLines(root, page)
	var peers []struct {
		n     int
		lines []string
	}
	for _, d := range []int{-4, -2, -1, 1, 2, 4} {
		if n := page + d; n > 0 {
			peers = append(peers, struct {
				n     int
				lines []string
			}{n, physicalLines(root, n)})
		}
	}
	for _, bottom := range []bool{false, true} {
		i, ok := physicalEdge(lines, bottom)
		if !ok {
			break
		}
		key := edgeKey(lines[i], page)
		if key == "" || len([]rune(key)) > 180 || strings.ContainsAny(key[len(key)-1:], ".!?") {
			continue
		}
		count := 0
		for _, p := range peers {
			if j, ok := physicalEdge(p.lines, bottom); ok && edgeKey(p.lines[j], p.n) == key {
				count++
			}
		}
		if count < 2 {
			continue
		}
		if glyphs := pageGlyphs(root, page); len(glyphs) > 0 {
			var band strings.Builder
			for _, g := range glyphs {
				if (!bottom && g.y1 <= .10) || (bottom && g.y0 >= .90) {
					band.WriteString(g.text)
				}
			}
			if !strings.Contains(compactBoundary(band.String()), compactBoundary(lines[i])) {
				continue
			}
		} else if key == strings.ToLower(strings.Join(strings.Fields(lines[i]), " ")) && !publicationHeader.MatchString(key) {
			continue
		}
		if bottom {
			lines = lines[:i]
		} else {
			lines = lines[i+1:]
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

var printedNote = regexp.MustCompile(`(?m)^[ \t]*(\d{1,3})(?:[A-Z][a-z]|www\.|https?://)`)
var sentenceCall = regexp.MustCompile(`(?:[A-Za-z][\w'-]*[, \t\r\n]+){1,3}[A-Za-z][\w'-]*[.!?](\d{1,3})\b`)

func separateNoteCalls(source string, blocks []Object) string {
	nums := map[string]bool{}
	for _, b := range blocks {
		if b["role"] == "footnote" {
			nums[fmt.Sprint(b["num"])] = true
		}
	}
	for _, m := range printedNote.FindAllStringSubmatch(source, -1) {
		nums[m[1]] = true
	}
	data := []byte(source)
	for _, m := range sentenceCall.FindAllStringSubmatchIndex(source, -1) {
		if nums[source[m[2]:m[3]]] && (m[1] == len(source) || strings.ContainsAny(source[m[1]:m[1]+1], " \t\r\n")) {
			for i := m[2]; i < m[3]; i++ {
				data[i] = ' '
			}
		}
	}
	return string(data)
}

type layoutRow struct {
	offset                   int
	top, height, left, width float64
	gaps                     [][2]float64
}

func median(values []float64) float64 {
	sort.Float64s(values)
	return (values[(len(values)-1)/2] + values[len(values)/2]) / 2
}
func adjacentLayout(a, b layoutRow) bool {
	return b.top > a.top && b.top-a.top <= 2*max(a.height, b.height)
}

// Offsets are UTF-8 byte positions in source, shared with the phrase matcher.
func layoutLines(source string, glyphs []printedGlyph, boxes [][4]float64, hasTable bool) (map[int]bool, map[int]bool) {
	illustration, columns := map[int]bool{}, map[int]bool{}
	var stream strings.Builder
	var indices []int
	for i, g := range glyphs {
		k := compactBoundary(g.text)
		stream.WriteString(k)
		for j := 0; j < len(k); j++ {
			indices = append(indices, i)
		}
	}
	text := stream.String()
	cursor, offset := 0, 0
	var rows []layoutRow
	for _, line := range strings.SplitAfter(source, "\n") {
		row := layoutRow{offset: offset}
		offset += len(line)
		if strings.TrimSpace(line) == "" {
			continue
		}
		key := compactBoundary(line)
		at := strings.Index(text[cursor:], key)
		if key != "" && at >= 0 {
			at += cursor
			cursor = at + len(key)
			var gs []printedGlyph
			var widths, heights []float64
			for j := at; j < cursor; {
				g := glyphs[indices[j]]
				gs = append(gs, g)
				widths = append(widths, g.x1-g.x0)
				heights = append(heights, g.y1-g.y0)
				index := indices[j]
				for j < cursor && indices[j] == index {
					j++
				}
			}
			row.width = median(widths)
			row.height = median(heights)
			row.left = gs[0].x0
			row.top = gs[0].y0
			for _, box := range boxes {
				inside := true
				for _, g := range gs {
					x, y := (g.x0+g.x1)/2, (g.y0+g.y1)/2
					if x < box[0] || x > box[2] || y < box[1] || y > box[3] {
						inside = false
						break
					}
				}
				if inside {
					illustration[row.offset] = true
					break
				}
			}
			for i, g := range gs {
				row.top = min(row.top, g.y0)
				if i == 0 {
					continue
				}
				prev := gs[i-1]
				if row.width > 0 && g.x0-prev.x1 > 4*row.width && math.Abs(g.y0-prev.y0) < min(g.y1-g.y0, prev.y1-prev.y0)/2 {
					row.gaps = append(row.gaps, [2]float64{prev.x1, g.x0})
				}
			}
		}
		rows = append(rows, row)
	}
	for i := 1; i < len(rows); i++ {
		a, b := rows[i-1], rows[i]
		if !adjacentLayout(a, b) {
			continue
		}
		for _, gap := range a.gaps {
			for _, next := range b.gaps {
				if min(gap[1], next[1]) > max(gap[0], next[0]) {
					columns[a.offset] = true
					columns[b.offset] = true
				}
			}
			if hasTable && i+1 < len(rows) {
				c := rows[i+1]
				if adjacentLayout(b, c) && math.Abs(b.left-gap[1]) <= b.width && math.Abs(c.left-gap[1]) <= c.width {
					columns[a.offset] = true
					columns[b.offset] = true
					columns[c.offset] = true
				}
			}
		}
	}
	return illustration, columns
}
