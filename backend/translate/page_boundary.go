package translate

import (
	"maps"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hyskr/easyread/backend/store"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var (
	markdownLinkTextRE      = regexp.MustCompile(`\[((?:\\.|[^\]\\\n])*)\]\([^)\s]*\)`)
	boundaryCaptionPrefixRE = regexp.MustCompile(`(?i)^(?:Fig(?:ure)?\.?|Table|Algorithm)\s+(?:\d|[IVXLCDM]+\b)`)
	boundarySkipSyntaxRE    = regexp.MustCompile(`[\[\]{}=$\\|]`)
	boundaryHeadingRE       = regexp.MustCompile(`(?m)^(?:([IVXLCDM]+\s*[-–—]\s*|\d+(?:\.\d+)*\.?\s+)|(?:[A-Z]|[IVXLCDM]+)\.\s+)[A-Z]`)
	displacedSectionRE      = regexp.MustCompile(`(?:^|\n)[IVXLCDM]{1,7}\s+[-–—]\s+([A-Z][^\n]{8,150}(?:\n[^\n]{1,80})?)\z`)
	paraSplitRE             = regexp.MustCompile(`\n[ \t]*\n+`)
	standaloneSentenceRE    = regexp.MustCompile(`^[A-Z][\w'’ -]{4,70}[.!?]$`)
)

func compactBoundary(text string) string {
	folded := cases.Fold().String(norm.NFKC.String(text))
	var b strings.Builder
	b.Grow(len(folded))
	for _, r := range folded {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func asciiLetters(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range strings.ToLower(text) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

var listMarker = regexp.MustCompile(`^(?:[A-Za-z]|\d{1,3}|[IVXLCDM]+)[.)]\s+`)

func openingPhrases(source string, start, end int, boundaries map[int]bool, listed, shortTail bool) []string {
	lines := []string{}
	length := 0
	offset := start
	for _, raw := range strings.SplitAfter(source[start:end], "\n") {
		if boundaries[strings.LastIndex(source[:offset], "\n")+1] {
			break
		}
		offset += len(raw)
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(lines) > 0 {
			prev := strings.TrimRight(lines[len(lines)-1], `"”’)]`)
			if strings.HasSuffix(prev, ".") || strings.HasSuffix(prev, "!") || strings.HasSuffix(prev, "?") {
				break
			}
		}
		if listed {
			line = listMarker.ReplaceAllString(line, "")
		}
		firstRune, _ := utf8.DecodeRuneInString(line)
		if !unicode.IsLetter(firstRune) || boundaryCaptionPrefixRE.MatchString(line) {
			break
		}
		if !shortTail && len(strings.Fields(line)) < 5 {
			lastRune, _ := utf8.DecodeLastRuneInString(line)
			if !strings.ContainsRune(".!?:,-", lastRune) {
				break
			}
		}
		lines = append(lines, line)
		length += len([]rune(line))
		if length > 1600 {
			break
		}
	}
	text := strings.Join(lines, " ")
	runes := []rune(text)
	cuts := append(englishSentenceCuts(text), len(runes))
	out := []string{}
	start = 0
	for _, end := range cuts {
		phrase := strings.TrimSpace(string(runes[start:end]))
		start = end
		trimmed := strings.TrimRight(phrase, `"”’)]`)
		if !(strings.HasSuffix(trimmed, ".") || strings.HasSuffix(trimmed, "!") || strings.HasSuffix(trimmed, "?")) {
			continue
		}
		if !shortTail && len(strings.Fields(phrase)) < 5 || len([]rune(phrase)) > 600 || boundarySkipSyntaxRE.MatchString(phrase) {
			continue
		}
		out = append(out, phrase)
	}
	return out
}

func displacedHeading(ws *store.Workspace, batch []int, blocks []any, openingPage int) int {
	candidatesMap := map[int]bool{}
	inBatch := map[int]bool{}
	for _, p := range batch {
		inBatch[p] = true
		candidatesMap[p] = true
		candidatesMap[p+1] = true
	}
	candidates := make([]int, 0, len(candidatesMap))
	for n := range candidatesMap {
		candidates = append(candidates, n)
	}
	sort.Ints(candidates)
	for _, n := range candidates {
		if n < 2 || (openingPage > 0 && openingPage != n) {
			continue
		}

		previous := strings.TrimSpace(sourceText(ws.Root, n-1))
		loc := displacedSectionRE.FindStringSubmatchIndex(previous)
		if loc == nil || tableOpening(ws.Root, n, blocks) {
			continue
		}
		paragraphs := paraSplitRE.Split(strings.TrimSpace(sourceText(ws.Root, n)), 4)
		if len(paragraphs) < 3 || !strings.HasSuffix(strings.TrimRightFunc(paragraphs[0], unicode.IsSpace), ":") {
			continue
		}
		opening := make([]string, 3)
		shortOpening := false
		for i := 0; i < 3; i++ {
			opening[i] = asciiLetters(paragraphs[i])
			if len(opening[i]) < 20 {
				shortOpening = true
				break
			}
		}
		if shortOpening {
			continue
		}
		if inBatch[n-1] {
			title := asciiLetters(previous[loc[2]:loc[3]])
			preceding := []Object{}
			hasHeading := false
			for _, raw := range blocks {
				b := Obj(raw)
				if Num(b["page"]) != n-1 {
					continue
				}
				preceding = append(preceding, b)
				if Str(b["type"]) == "heading" && strings.Contains(asciiLetters(Str(b["en"])), title) {
					hasHeading = true
				}
			}
			if !hasHeading {
				return n - 1
			}
			beforeText := strings.TrimRightFunc(previous[:loc[0]], unicode.IsSpace)
			if beforeText != "" {
				beforeLines := strings.Split(beforeText, "\n")
				lastBefore := strings.TrimSpace(beforeLines[len(beforeLines)-1])
				if standaloneSentenceRE.MatchString(lastBefore) {
					lineLetters := asciiLetters(lastBefore)
					hasStandalone := false
					for _, b := range preceding {
						if Str(b["type"]) == "para" && strings.Contains(asciiLetters(Str(b["en"])), lineLetters) {
							hasStandalone = true
							break
						}
					}
					if !hasStandalone {
						return n - 1
					}
				}
			}
		}
		var first Object
		for _, raw := range blocks {
			b := Obj(raw)
			if Num(b["page"]) == n {
				first = b
				break
			}
		}
		if first != nil && Str(first["type"]) == "heading" && strings.Contains(asciiLetters(Str(first["en"])), strings.Join(opening, "")) {
			return n
		}
	}
	return 0
}

var paragraphBreak = regexp.MustCompile(`[.!?][ \r\t\n]*\n[ \r\t\n]*[A-Z]`)

func beforeHeadingPhrases(source string, blocks []Object, boundaries map[int]bool, listed bool) []string {
	for _, m := range boundaryHeadingRE.FindAllStringSubmatchIndex(firstRunes(source, 2000), -1) {
		if m[2] < 0 {
			rest, _ := afterPrintedBlocks(source[m[0]:], blocks, false)
			if rest == source[m[0]:] {
				continue
			}
		}
		var out []string
		for _, br := range paragraphBreak.FindAllStringIndex(source[:m[0]], -1) {
			out = append(out, openingPhrases(source, br[1]-1, m[0], boundaries, listed, false)...)
		}
		return out
	}
	return nil
}
func wordMatch(words []string, s string) []int {
	if len(words) == 0 {
		return nil
	}
	pattern := make([]string, len(words))
	for i, w := range words {
		pattern[i] = regexp.QuoteMeta(w)
	}
	return regexp.MustCompile(strings.Join(pattern, `\s+`)).FindStringIndex(s)
}

var gapCaption = regexp.MustCompile(`(?:Figure|Table|Algorithm)\s+\d+\s*:`)

func untilNextBlock(source, phrase string, blocks []Object, boundaries map[int]bool) []string {
	match := wordMatch(strings.Fields(phrase), source)
	if match == nil {
		return nil
	}
	start, end := match[1], len(source)+1
	for _, b := range blocks {
		if strings.HasPrefix(Str(b["id"]), "boundary-") {
			continue
		}
		words := strings.Fields(comparisonText(b))
		m := wordMatch(words[:min(8, len(words))], firstRunes(source[start:], 1200))
		if m != nil {
			end = min(end, start+m[0])
		}
	}
	if end > len(source) {
		return nil
	}
	for pos := range boundaries {
		if pos >= start && pos < end {
			return nil
		}
	}
	gap := strings.Join(strings.Fields(source[start:end]), " ")
	if boundarySkipSyntaxRE.MatchString(gap) || gapCaption.MatchString(gap) {
		return nil
	}
	var out []string
	r := []rune(gap)
	begin := 0
	for _, cut := range append(englishSentenceCuts(gap), len(r)) {
		sentence := strings.TrimSpace(string(r[begin:cut]))
		first, _ := utf8.DecodeRuneInString(sentence)
		if !unicode.IsUpper(first) || !sentenceEnd(sentence) || len(strings.Fields(sentence)) < 2 || len([]rune(sentence)) > 600 {
			break
		}
		out = append(out, sentence)
		begin = cut
	}
	return out
}
func sentenceEnd(s string) bool {
	return strings.ContainsAny(lastRunes(strings.TrimRight(s, "\"”’)]"), 1), ".!?")
}

type BoundaryFinding struct {
	Page                int
	Phrase              string
	Independent         bool
	Copies              int
	Printed, LeftSource string
	AlreadySaved        bool
}

func tableOpening(root string, page int, blocks []any) bool {
	if startsWithContinuedTable(boundarySource(root, page)) {
		return true
	}
	for i := len(blocks) - 1; i >= 0; i-- {
		b := Obj(blocks[i])
		if Num(b["page"]) == page-1 && (Str(b["role"]) == "" || b["role"] == "abstract") {
			return b["type"] == "table"
		}
	}
	return false
}
func printedBlocks(blocks []Object) string {
	var parts []string
	for _, b := range blocks {
		parts = append(parts, comparisonText(b))
	}
	return compactBoundary(strings.Join(parts, " "))
}
func boundaryFindings(ws *store.Workspace, batch []int, blocks, references []any, onlyPage int, paper Object, ownership bool) []BoundaryFinding {
	byPage := map[int][]Object{}
	referenceStart := int(^uint(0) >> 1)
	collect := func(raw any, stored bool) {
		b := Obj(raw)
		n := Num(b["page"])
		if b["type"] == "references" && n > 0 {
			referenceStart = min(referenceStart, n)
		}
		if contains(batch, n) != stored {
			byPage[n] = append(byPage[n], b)
		}
	}
	for _, b := range List(paper["blocks"]) {
		collect(b, true)
	}
	for _, b := range blocks {
		collect(b, false)
	}
	edges := []int{onlyPage}
	if onlyPage == 0 {
		edges = nil
		for _, n := range batch {
			edges = append(edges, n, n+1)
		}
		edges = unique(edges)
	}
	var out []BoundaryFinding
	for _, n := range edges {
		prev, next := byPage[n-1], byPage[n]
		if n < 2 || len(next) == 0 {
			continue
		}
		leftSrc, rightSrc := boundarySource(ws.Root, n-1), boundarySource(ws.Root, n)
		if leftSrc == "" || rightSrc == "" || startsWithContinuedTable(rightSrc) {
			continue
		}
		var last Object
		for i := len(prev) - 1; i >= 0; i-- {
			if Str(prev[i]["role"]) == "" || prev[i]["role"] == "abstract" {
				last = prev[i]
				break
			}
		}
		if last["type"] == "table" {
			continue
		}
		left, right := printedBlocks(prev), printedBlocks(next)
		pl, pr := compactBoundary(leftSrc), compactBoundary(rightSrc)
		var boxes [][4]float64
		hasTable, listed := false, false
		for _, b := range next {
			switch b["type"] {
			case "figure":
				coords := List(b["abox"])
				if len(coords) == 0 {
					coords = List(b["box"])
				}
				if len(coords) == 4 {
					var box [4]float64
					for i, v := range coords {
						f, _ := v.(float64)
						box[i] = max(0, min(1, f))
					}
					if box[2]-box[0] >= .02 && box[3]-box[1] >= .02 {
						boxes = append(boxes, box)
					}
				}
			case "table":
				hasTable = hasTable || Str(b["caption_en"]) != ""
			case "list":
				listed = true
			}
		}
		figures, bounds := layoutLines(rightSrc, pageGlyphs(ws.Root, n), boxes, hasTable)
		maps.Copy(bounds, figures)
		rightSrc = separateNoteCalls(rightSrc, next)
		start := 0
		for _, line := range strings.SplitAfter(rightSrc, "\n") {
			if strings.TrimSpace(line) != "" && !figures[start] {
				break
			}
			start += len(line)
		}
		opening, kind := afterPrintedBlocks(rightSrc[start:], next, true)
		if n >= referenceStart {
			refs := references
			if !contains(batch, n) {
				refs = List(paper["references"])
			}
			for _, ref := range refs {
				if text := Str(Obj(ref)["text"]); strings.TrimSpace(text) != "" {
					if rest := afterPrintedText(opening, text, false); rest != opening {
						opening, kind = rest, "references"
					}
				}
			}
		}
		first, _ := utf8.DecodeRuneInString(opening)
		standalone := kind == "heading" || sentenceEnd(leftSrc) && unicode.IsUpper(first)
		if kind != "heading" {
			tail := lastRunes(pl, 24)
			if len(prev) > 0 {
				if last["type"] != "para" || len([]rune(tail)) < 12 || !strings.Contains(compactBoundary(comparisonText(last)), tail) {
					continue
				}
			} else if !contains(batch, n) || right == "" || !strings.Contains(pr, firstRunes(right, 24)) {
				continue
			}
		}
		shortTail := len(prev) > 0 && !standalone && unicode.IsLower(first) && !strings.ContainsAny(lastRunes(leftSrc, 1), ".!?:")
		phrases := openingPhrases(rightSrc, len(rightSrc)-len(opening), len(rightSrc), bounds, listed, shortTail)
		independent := map[string]bool{}
		for i, p := range phrases {
			independent[p] = standalone || i > 0
		}
		var extra []string
		if ownership && !standalone && len(phrases) > 0 {
			last := phrases[len(phrases)-1]
			if !strings.Contains(right, compactBoundary(last)) {
				extra = untilNextBlock(rightSrc, last, next, bounds)
			}
		}
		for _, p := range append(extra, beforeHeadingPhrases(rightSrc, next, bounds, listed)...) {
			if _, ok := independent[p]; !ok {
				phrases = append(phrases, p)
			}
			independent[p] = true
		}
		for _, phrase := range phrases {
			newPara := independent[phrase]
			if len(prev) == 0 && !newPara {
				continue
			}
			key := compactBoundary(phrase)
			if key == "" || strings.Count(pr, key) != 1 || strings.Contains(pl, key) {
				continue
			}
			copies := strings.Count(left+right, key)
			moveTail := shortTail && !newPara && strings.Contains(right, key) && !strings.Contains(left, key)
			moveNext := newPara && contains(ints(Obj(paper["translation"])["boundary_starts"]), n) && strings.Contains(left, key)
			if copies == 1 && !(ownership && (moveTail || moveNext)) || copies == 0 && !contains(batch, n) && newPara {
				continue
			}
			saved, current := "", left
			if !contains(batch, n-1) {
				saved = left
			}
			if contains(batch, n) {
				current = right
			} else {
				saved += right
			}
			already := strings.Contains(saved, key)
			if already && !strings.Contains(current, key) {
				continue
			}
			out = append(out, BoundaryFinding{n, phrase, newPara, copies, rightSrc, leftSrc, already})
		}
	}
	return out
}
