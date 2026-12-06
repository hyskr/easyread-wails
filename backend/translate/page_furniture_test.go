package translate

import (
	"fmt"
	"strings"
	"testing"
)

func TestRunningPublicationAndNoteCalls(t *testing.T) {
	ws := workspace(t, Object{})
	for _, n := range []int{1, 3, 5} {
		writePrintedPage(t, ws, n, fmt.Sprintf("%d\nProceedings of the annual measurement conference\n%s\n%d", n, openingText, n))
	}
	if got := boundarySource(ws.Root, 3); got != openingText {
		t.Fatal(got)
	}
	source := "We recorded the result.3 It was 3.14.\n3Experimental details."
	got := separateNoteCalls(source, nil)
	if len(got) != len(source) || !strings.Contains(got, "result.  It was 3.14.") {
		t.Fatal(got)
	}
}
func TestFigureAndAdjacentColumnOffsets(t *testing.T) {
	rows := [][]string{{"diagram"}, {"A", "values"}, {"B", "group"}, {"prose"}}
	var glyphs []printedGlyph
	var lines []string
	for i, row := range rows {
		lines = append(lines, strings.Join(row, "  "))
		for col, word := range row {
			x := .1 + float64(col)*.3
			y := .05 + float64(i)*.02
			for _, r := range word {
				glyphs = append(glyphs, printedGlyph{string(r), x, y, x + .004, y + .012})
				x += .005
			}
		}
	}
	source := strings.Join(lines, "\n")
	figure, columns := layoutLines(source, glyphs, [][4]float64{{.05, 0, .3, .065}}, false)
	if len(figure) != 1 || !figure[0] || len(columns) != 2 || !columns[strings.Index(source, "A")] || !columns[strings.Index(source, "B")] {
		t.Fatal(figure, columns)
	}
}
func TestFormattedPrintedHeadingAndCaption(t *testing.T) {
	blocks := []Object{{"type": "heading", "num": "B", "en": `[Red](#red) &amp; $\mathbf{\beta}$`}, {"type": "figure", "num": "S1", "caption_en": "Assay results."}}
	text, kind := afterPrintedBlocks("B. Red & β\nFig. S1: Assay results.\n"+openingText, blocks, true)
	if text != openingText || kind != "figure" {
		t.Fatal(text, kind)
	}
	if got := comparisonText(Object{"type": "para", "en": "`&amp;` and [a &amp; b](#link) &#945;"}); got != "`&amp;` and a &amp; b α" {
		t.Fatal(got)
	}
	if text, _ = afterPrintedBlocks("Results improved in this experiment.", []Object{{"type": "heading", "en": "Results"}}, true); !strings.HasPrefix(text, "Results") {
		t.Fatal(text)
	}
}
