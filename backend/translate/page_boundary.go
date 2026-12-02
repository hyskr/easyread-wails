package translate

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hyskr/easyread/backend/store"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// BoundaryMismatch reports a duplicated or dropped sentence across a page break so a batch retry can resolve ownership.
type BoundaryMismatch struct {
	Page       int
	Correction string
}

func (e *BoundaryMismatch) Error() string {
	return fmt.Sprintf("page %d opening text omitted or duplicated", e.Page)
}

var (
	markdownLinkTextRE      = regexp.MustCompile(`\[((?:\\.|[^\]\\\n])*)\]\([^)\s]*\)`)
	boundaryCaptionPrefixRE = regexp.MustCompile(`(?i)^(?:Fig(?:ure)?\.?|Table|Algorithm)\s+\d`)
	boundarySkipSyntaxRE    = regexp.MustCompile(`[\[\]{}=$\\|]`)
	boundaryHeadingRE       = regexp.MustCompile(`(?m)^(?:[IVXLCDM]+\s*[-–—]\s*|\d+(?:\.\d+)*\.?\s+)[A-Z]`)
	continuationWordRE      = regexp.MustCompile(`\b(?:because|although|that|which|whose|whereas|and|or|the)$`)
	openingContRE           = regexp.MustCompile(`^[a-z][a-z']*(?:\s+[A-Za-z]+){5}\b`)
	displacedSectionRE      = regexp.MustCompile(`(?:^|\n)[IVXLCDM]{1,7}\s+[-–—]\s+([A-Z][^\n]{8,150}(?:\n[^\n]{1,80})?)\z`)
	paraSplitRE             = regexp.MustCompile(`\n[ \t]*\n+`)
	standaloneSentenceRE    = regexp.MustCompile(`^[A-Z][\w'’ -]{4,70}[.!?]$`)
)

func blockEnglish(b Object) string {
	var text string
	switch Str(b["type"]) {
	case "list":
		parts := make([]string, 0, len(List(b["items"])))
		for _, it := range List(b["items"]) {
			parts = append(parts, Str(Obj(it)["en"]))
		}
		text = strings.Join(parts, " ")
	case "table", "figure":
		text = Str(b["caption_en"])
	default:
		text = Str(b["en"])
	}
	return markdownLinkTextRE.ReplaceAllString(text, "$1")
}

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

func openingPhrases(source string) []string {
	lines := []string{}
	length := 0
	for _, raw := range strings.Split(source, "\n") {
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
		firstRune, _ := utf8.DecodeRuneInString(line)
		if !unicode.IsLetter(firstRune) || boundaryCaptionPrefixRE.MatchString(line) {
			break
		}
		if len(strings.Fields(line)) < 5 {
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
	start := 0
	for _, end := range cuts {
		phrase := strings.TrimSpace(string(runes[start:end]))
		start = end
		trimmed := strings.TrimRight(phrase, `"”’)]`)
		if !(strings.HasSuffix(trimmed, ".") || strings.HasSuffix(trimmed, "!") || strings.HasSuffix(trimmed, "?")) {
			continue
		}
		if len(strings.Fields(phrase)) < 5 || len([]rune(phrase)) > 600 || boundarySkipSyntaxRE.MatchString(phrase) {
			continue
		}
		out = append(out, phrase)
	}
	return out
}

func splitParagraphsOnBoundary(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	parts := []string{}
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '\n' {
			continue
		}
		left := strings.TrimRightFunc(text[:i], unicode.IsSpace)
		right := strings.TrimLeftFunc(text[i+1:], unicode.IsSpace)
		if left == "" || right == "" {
			continue
		}
		lastLeft := left[len(left)-1]
		firstRight := right[0]
		if (lastLeft == '.' || lastLeft == '!' || lastLeft == '?') && firstRight >= 'A' && firstRight <= 'Z' {
			parts = append(parts, text[start:i])
			start = i + 1
		}
	}
	parts = append(parts, text[start:])
	return parts
}

func beforeHeadingPhrases(source string) []string {
	prefix := firstRunes(source, 2000)
	loc := boundaryHeadingRE.FindStringIndex(prefix)
	if loc == nil {
		return nil
	}
	paragraphs := splitParagraphsOnBoundary(prefix[:loc[0]])
	if len(paragraphs) <= 1 {
		return nil
	}
	out := []string{}
	for _, p := range paragraphs[1:] {
		out = append(out, openingPhrases(p)...)
	}
	return out
}

func boundarySource(root string, page int) string {
	raw := strings.TrimSpace(sourceText(root, page))
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == strconv.Itoa(page) {
		lines = lines[:len(lines)-1]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func checkPageBoundary(ws *store.Workspace, paper Object, batch []int, blocks []any) error {
	neighbors := map[int]bool{}
	for _, p := range batch {
		neighbors[p-1] = true
		neighbors[p+1] = true
	}
	for _, p := range batch {
		delete(neighbors, p)
	}
	byPage := map[int][]Object{}
	for _, raw := range List(paper["blocks"]) {
		b := Obj(raw)
		p := Num(b["page"])
		if neighbors[p] {
			byPage[p] = append(byPage[p], b)
		}
	}
	inBatch := map[int]bool{}
	for _, p := range batch {
		inBatch[p] = true
	}
	for _, raw := range blocks {
		b := Obj(raw)
		p := Num(b["page"])
		if inBatch[p] {
			byPage[p] = append(byPage[p], b)
		}
	}

	sources := map[int]string{}
	src := func(page int) string {
		if s, ok := sources[page]; ok {
			return s
		}
		s := boundarySource(ws.Root, page)
		sources[page] = s
		return s
	}

	candidatesMap := map[int]bool{}
	for _, p := range batch {
		candidatesMap[p] = true
		candidatesMap[p+1] = true
	}
	candidates := make([]int, 0, len(candidatesMap))
	for p := range candidatesMap {
		candidates = append(candidates, p)
	}
	sort.Ints(candidates)

	for _, page := range candidates {
		if page <= 1 || len(byPage[page]) == 0 {
			continue
		}
		leftSrc, rightSrc := src(page-1), src(page)
		if leftSrc == "" || rightSrc == "" {
			continue
		}
		previous := byPage[page-1]
		leftParts := make([]string, 0, len(previous))
		for _, b := range previous {
			leftParts = append(leftParts, blockEnglish(b))
		}
		rightParts := make([]string, 0, len(byPage[page]))
		for _, b := range byPage[page] {
			rightParts = append(rightParts, blockEnglish(b))
		}
		left := compactBoundary(strings.Join(leftParts, " "))
		right := compactBoundary(strings.Join(rightParts, " "))
		printedLeft, printedRight := compactBoundary(leftSrc), compactBoundary(rightSrc)

		var last Object
		for i := len(previous) - 1; i >= 0; i-- {
			if Str(previous[i]["role"]) == "" {
				last = previous[i]
				break
			}
		}
		tail := lastRunes(printedLeft, 24)
		firstRightRune, _ := utf8.DecodeRuneInString(rightSrc)
		standalone := (strings.HasSuffix(leftSrc, ".") || strings.HasSuffix(leftSrc, "!") || strings.HasSuffix(leftSrc, "?")) && unicode.IsUpper(firstRightRune)
		if len(previous) > 0 {
			if last == nil || Str(last["type"]) != "para" || len([]rune(tail)) < 12 || !strings.Contains(compactBoundary(blockEnglish(last)), tail) {
				continue
			}
		} else if !(inBatch[page] && right != "" && strings.Contains(printedRight, firstRunes(right, 24))) {
			continue
		}

		type phraseEntry struct {
			phrase       string
			newParagraph bool
		}
		entries := []phraseEntry{}
		indexOf := map[string]int{}
		addPhrase := func(phrase string, newPara bool) {
			if idx, ok := indexOf[phrase]; ok {
				entries[idx].newParagraph = newPara
				return
			}
			indexOf[phrase] = len(entries)
			entries = append(entries, phraseEntry{phrase: phrase, newParagraph: newPara})
		}
		for _, p := range openingPhrases(rightSrc) {
			addPhrase(p, standalone)
		}
		for _, p := range beforeHeadingPhrases(rightSrc) {
			addPhrase(p, true)
		}

		instructions := []string{}
		for _, entry := range entries {
			if len(previous) == 0 && !entry.newParagraph {
				continue // A continuation can still be supplied by the other worker.
			}
			key := compactBoundary(entry.phrase)
			if key == "" || strings.Count(printedRight, key) != 1 || strings.Contains(printedLeft, key) {
				continue
			}
			copies := strings.Count(left+right, key)
			if copies == 1 {
				continue
			}
			// Never ask a retry of the previous page to absorb a new paragraph starting on the next page.
			if copies == 0 && !inBatch[page] && entry.newParagraph {
				continue
			}
			saved := ""
			if !inBatch[page-1] {
				saved += left
			}
			if !inBatch[page] {
				saved += right
			}
			currentSide := left
			if inBatch[page] {
				currentSide = right
			}
			if saved != "" && strings.Contains(saved, key) && !strings.Contains(currentSide, key) {
				continue // Both duplicates exist in stored data outside this batch.
			}
			action := "preserve it once completely in both original and translation"
			if saved != "" && strings.Contains(saved, key) {
				action = "omit it in this batch because an adjacent saved page already contains it"
			}
			instructions = append(instructions, fmt.Sprintf("Page %d opening %q: %s. Keep all other body text normally.", page, entry.phrase, action))
		}
		if len(instructions) > 0 {
			return &BoundaryMismatch{Page: page, Correction: strings.Join(instructions, "\n")}
		}
	}
	return nil
}

func missingContinuation(ws *store.Workspace, paper Object, batch []int, blocks []any) int {
	if len(batch) == 0 {
		return 0
	}
	neighbors := map[int]bool{batch[0] - 1: true, batch[len(batch)-1] + 1: true}
	inBatch := map[int]bool{}
	for _, p := range batch {
		inBatch[p] = true
		delete(neighbors, p)
	}
	byPage := map[int][]Object{}
	for _, raw := range List(paper["blocks"]) {
		b := Obj(raw)
		p := Num(b["page"])
		if neighbors[p] {
			byPage[p] = append(byPage[p], b)
		}
	}
	for _, raw := range blocks {
		b := Obj(raw)
		p := Num(b["page"])
		if inBatch[p] {
			byPage[p] = append(byPage[p], b)
		}
	}
	pages := make([]int, 0, len(byPage))
	for p := range byPage {
		pages = append(pages, p)
	}
	sort.Ints(pages)
	for _, n := range pages {
		prevBlocks := byPage[n-1]
		currBlocks := byPage[n]
		if len(prevBlocks) == 0 || len(currBlocks) == 0 {
			continue
		}
		last := prevBlocks[len(prevBlocks)-1]
		first := currBlocks[0]
		if Str(last["type"]) != "para" || Str(last["role"]) != "" || Str(first["type"]) != "heading" {
			continue
		}
		end := strings.TrimRightFunc(Str(last["en"]), unicode.IsSpace)
		if !continuationWordRE.MatchString(end) {
			continue
		}
		tail := asciiLetters(end)
		if len(tail) > 48 {
			tail = tail[len(tail)-48:]
		}
		if len(tail) < 20 || !strings.HasSuffix(asciiLetters(sourceText(ws.Root, n-1)), tail) {
			continue
		}
		src := strings.TrimLeftFunc(sourceText(ws.Root, n), unicode.IsSpace)
		loc := openingContRE.FindStringIndex(src)
		heading := asciiLetters(Str(first["en"]))
		if loc == nil || heading == "" || !strings.Contains(asciiLetters(src[loc[1]:]), heading) {
			continue
		}
		probe := asciiLetters(src[loc[0]:loc[1]])
		if probe == "" {
			continue
		}
		found := false
		for _, b := range append(append([]Object{}, prevBlocks...), currBlocks...) {
			raw, _ := json.Marshal(b)
			if strings.Contains(asciiLetters(string(raw)), probe) {
				found = true
				break
			}
		}
		if !found {
			return n
		}
	}
	return 0
}

func displacedHeading(ws *store.Workspace, batch []int, blocks []any) int {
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
		if n < 2 {
			continue
		}
		previous := strings.TrimSpace(sourceText(ws.Root, n-1))
		loc := displacedSectionRE.FindStringSubmatchIndex(previous)
		if loc == nil {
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
