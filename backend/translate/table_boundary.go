package translate

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// A continued row is stored on each physical page, with its owner named on
// the continuation page. This also works for single-page retries and parallel lanes.
type tableSeam struct {
	number              string
	labels, tail, carry []string
	nextLabel           string
}
type tableWord struct {
	text         string
	x, y, height float64
}
type tablePage struct {
	number    string
	continued bool
	labels    []string
	lines     [][]string
	firstX    []float64
	left      float64
}

var tableTitle = regexp.MustCompile(`(?i)^\s*(?:\*{1,2})?(?:table\s+|(?:续)?表\s*)([a-z]?\d+(?:[.\-]\d+)*|[ivxlcdm]+)\b`)
var continuedTitle = regexp.MustCompile(`(?i)\bcont(?:inued|[’']?d)\b|续表|接上表`)
var headerGap = regexp.MustCompile(`\s{2,}`)

func tableKey(s string) string {
	s = printedTableLink.ReplaceAllString(s, "$1")
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

var printedTableLink = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)

// Use Poppler's cached word boxes. Its layout-text spaces alone are not
// column boundaries: long lines in proportional fonts can reach the next column.
func physicalTable(root string, page int) (tablePage, bool) {
	var out tablePage
	lines := strings.Split(sourceText(root, page), "\n")
	for i, line := range lines {
		m := tableTitle.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		j := i + 1
		for j < len(lines) && strings.TrimSpace(lines[j]) == "" {
			j++
		}
		if j == len(lines) {
			continue
		}
		headers := headerGap.Split(strings.TrimSpace(lines[j]), -1)
		if len(headers) < 2 {
			continue
		}
		if out.number != "" {
			return tablePage{}, false
		}
		out.number = strings.ToLower(m[1])
		out.continued = continuedTitle.MatchString(line)
		out.labels = headers
	}
	if out.number == "" {
		return out, false
	}
	raw, err := os.ReadFile(filepath.Join(root, "extract", fmt.Sprintf("page-%03d.chars.json", page)))
	if err != nil {
		return out, false
	}
	var glyphs [][]any
	if json.Unmarshal(raw, &glyphs) != nil {
		return out, false
	}
	var words []tableWord
	var token strings.Builder
	var w tableWord
	flush := func() {
		if token.Len() > 0 {
			w.text = token.String()
			words = append(words, w)
			token.Reset()
		}
	}
	for _, g := range glyphs {
		if len(g) != 5 {
			continue
		}
		s := Str(g[0])
		if strings.TrimSpace(s) == "" {
			flush()
			continue
		}
		if token.Len() == 0 {
			x, _ := g[1].(float64)
			y, _ := g[2].(float64)
			end, _ := g[4].(float64)
			w = tableWord{x: x, y: y, height: end - y}
		}
		token.WriteString(s)
	}
	flush()
	sort.SliceStable(words, func(i, j int) bool { return words[i].y < words[j].y })
	var starts []float64
	for len(words) > 0 {
		n := 1
		for n < len(words) && words[n].y-words[0].y < math.Max(.001, words[0].height*.48) {
			n++
		}
		line := words[:n]
		words = words[n:]
		sort.SliceStable(line, func(i, j int) bool { return line[i].x < line[j].x })
		if starts == nil {
			cols := []float64{}
			i := 0
			for _, h := range out.labels {
				if i >= len(line) {
					break
				}
				x := line[i].x
				want := tableKey(h)
				key := ""
				for i < len(line) && len(key) < len(want) {
					key += tableKey(line[i].text)
					i++
				}
				if key != want {
					break
				}
				cols = append(cols, x)
			}
			if len(cols) == len(out.labels) && i == len(line) {
				starts = cols
				out.left = cols[0]
			}
			continue
		}
		if line[0].y > .93 && len(line) == 1 && strings.Trim(line[0].text, "0123456789") == "" {
			continue
		}
		cells := make([]string, len(starts))
		for _, word := range line {
			col := sort.Search(len(starts), func(i int) bool { return starts[i] > word.x+.001 }) - 1
			if col < 0 {
				col = 0
			}
			cells[col] = strings.TrimSpace(cells[col] + " " + word.text)
		}
		out.lines = append(out.lines, cells)
		out.firstX = append(out.firstX, line[0].x)
	}
	return out, len(out.lines) > 0
}
func joinTableLines(lines [][]string) []string {
	cells := make([]string, len(lines[0]))
	for _, line := range lines {
		for c, s := range line {
			if s == "" {
				continue
			}
			sep := " "
			if cells[c] == "" || strings.HasSuffix(cells[c], "-") {
				sep = ""
			}
			cells[c] += sep + s
		}
	}
	return cells
}
func hasContinuationHeading(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if tableTitle.MatchString(line) && continuedTitle.MatchString(line) {
			return true
		}
	}
	return false
}

// Running heads and whitespace may precede the table caption.
func startsWithContinuedTable(text string) bool {
	lines := strings.SplitN(text, "\n", 7)
	return hasContinuationHeading(strings.Join(lines[:min(6, len(lines))], "\n"))
}

var trailingContinuedRE = regexp.MustCompile(`(?i)\s*(?:\(\s*cont(?:inued|[’']?d)?\s*\)|（\s*续\s*）)\s*$`)

func stripContinuedSuffix(s string) string {
	return strings.TrimSpace(trailingContinuedRE.ReplaceAllString(s, ""))
}

func tableSeams(root string, pages []int) map[int]tableSeam {
	out := map[int]tableSeam{}
	seen := map[int]bool{}
	cache := map[int]tablePage{}
	okCache := map[int]bool{}
	loadPage := func(page int) (tablePage, bool) {
		if ok, cached := okCache[page]; cached {
			return cache[page], ok
		}
		tp, ok := physicalTable(root, page)
		cache[page] = tp
		okCache[page] = ok
		return tp, ok
	}
	for _, p := range pages {
		for _, n := range []int{p, p + 1} {
			if n <= 1 || seen[n] {
				continue
			}
			seen[n] = true
			if !hasContinuationHeading(sourceText(root, n)) {
				continue
			}
			cur, ok := loadPage(n)
			if !ok || !cur.continued {
				continue
			}
			prev, ok := loadPage(n - 1)
			if !ok || prev.number != cur.number || !strings.EqualFold(strings.Join(prev.labels, "|"), strings.Join(cur.labels, "|")) {
				continue
			}
			first := 0
			for first < len(cur.lines) && cur.lines[first][0] == "" {
				first++
			}
			if first == 0 || first == len(cur.lines) {
				continue
			}
			last := -1
			for i, line := range prev.lines {
				if line[0] != "" && math.Abs(prev.firstX[i]-prev.left) < .001 {
					last = i
				}
			}
			if last < 0 {
				continue
			}
			label := cur.lines[first][0]
			for i := first + 1; i < len(cur.lines) && cur.lines[i][0] != "" && math.Abs(cur.firstX[i]-cur.left) > .001; i++ {
				label += " " + cur.lines[i][0]
			}
			tail := joinTableLines(prev.lines[last:])
			carry := joinTableLines(cur.lines[:first])
			out[n] = tableSeam{number: cur.number, labels: cur.labels, tail: tail, carry: carry, nextLabel: label}
		}
	}
	return out
}
func seamBlock(blocks []any, page int, s tableSeam) (Object, error) {
	var match Object
	for _, v := range blocks {
		b := Obj(v)
		if b["type"] != "table" || Num(b["page"]) != page {
			continue
		}
		head := List(b["head"])
		if len(head) == 0 || len(List(head[0])) != len(s.labels) {
			continue
		}
		caption := tableTitle.FindStringSubmatch(Str(b["caption_en"]))
		if caption == nil && !matchesTableRow(head[0], s.labels) {
			continue
		}
		if caption != nil && !strings.EqualFold(caption[1], s.number) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("ambiguous continued table %s on page %d", s.number, page)
		}
		match = b
	}
	if match == nil {
		return nil, fmt.Errorf("missing continued table %s on page %d", s.number, page)
	}
	return match, nil
}
func matchesTableRow(row any, cells []string) bool {
	values := List(row)
	if len(values) != len(cells) {
		return false
	}
	for i, s := range cells {
		if tableKey(Str(values[i])) != tableKey(s) {
			return false
		}
	}
	return true
}
func matrixRow(cells []string) []any {
	r := make([]any, len(cells))
	for i, v := range cells {
		r[i] = v
	}
	return r
}
func applyTableSeams(blocks []any, pages []int, seams map[int]tableSeam) error {
	for _, p := range pages {
		if s, ok := seams[p]; ok {
			b, err := seamBlock(blocks, p, s)
			if err != nil {
				return err
			}
			rows := List(b["rows"])
			first := 0
			for first < len(rows) {
				r := List(rows[first])
				if len(r) == len(s.labels) && tableKey(Str(r[0])) == tableKey(s.nextLabel) {
					break
				}
				if len(r) == 0 {
					return fmt.Errorf("page %d: malformed continuation row", p)
				}
				name := tableKey(Str(r[0]))
				owner := tableKey(stripContinuedSuffix(s.tail[0]))
				if name != "" && tableKey(stripContinuedSuffix(Str(r[0]))) != owner && name != "continued" {
					return fmt.Errorf("page %d: unexpected row %q before %q", p, r[0], s.nextLabel)
				}
				first++
			}
			if first == len(rows) {
				return fmt.Errorf("page %d: missing row %q after continued table row", p, s.nextLabel)
			}
			carry := append([]string(nil), s.carry...)
			carry[0] = stripContinuedSuffix(s.tail[0]) + " (continued)"
			if first != 1 || !matchesTableRow(rows[0], carry) {
				b["rows"] = append([]any{matrixRow(carry)}, rows[first:]...)
				delete(b, "rows_zh")
			}
		}
		if s, ok := seams[p+1]; ok {
			b, err := seamBlock(blocks, p, s)
			if err != nil {
				return err
			}
			rows := List(b["rows"])
			last := len(rows) - 1
			if last < 0 || len(List(rows[last])) == 0 || tableKey(Str(List(rows[last])[0])) != tableKey(s.tail[0]) {
				return fmt.Errorf("page %d: missing last table row %q", p, s.tail[0])
			}
			if !matchesTableRow(rows[last], s.tail) {
				rows[last] = matrixRow(s.tail)
				b["rows"] = rows
				delete(b, "rows_zh")
			}
		}
	}
	return nil
}
func validateSeamTranslations(blocks []any, pages []int, seams map[int]tableSeam) error {
	for _, p := range pages {
		for _, n := range []int{p, p + 1} {
			s, ok := seams[n]
			if !ok {
				continue
			}
			b, err := seamBlock(blocks, p, s)
			if err != nil {
				return err
			}
			rows := List(b["rows"])
			if len(rows) == 0 || !sameMatrixShape(b["rows"], b["rows_zh"]) {
				return fmt.Errorf("continued table %s on page %d lacks matching translated rows", s.number, p)
			}
			i := 0
			if n != p {
				i = len(rows) - 1
			}
			for j, v := range List(rows[i]) {
				if strings.TrimSpace(Str(v)) != "" && strings.TrimSpace(Str(List(List(b["rows_zh"])[i])[j])) == "" {
					return fmt.Errorf("continued table %s on page %d: missing translation in column %d", s.number, p, j+1)
				}
			}
		}
	}
	return nil
}
