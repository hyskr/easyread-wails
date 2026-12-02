package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestContinuedTableOwnsItsPhysicalText(t *testing.T) {
	seam := tableSeam{number: "1", nextLabel: "Next theory", labels: []string{"Theory", "Insights"}, tail: []string{"Prospect Theory", "Start of insight."}, carry: []string{"", "Previously omitted conclusion."}}
	prev := Object{"type": "table", "page": 11, "caption_en": "Table 1", "head": []any{[]any{"Theory", "Insights"}}, "rows": []any{[]any{"Prospect Theory", "Start of insight. Previously omitted conclusion."}}, "rows_zh": []any{[]any{"前景理论", "含重复内容"}}}
	curr := Object{"type": "table", "page": 12, "caption_en": "Table 1 (continued)", "head": prev["head"], "rows": []any{[]any{"Next theory", "Next insight."}}, "rows_zh": []any{[]any{"下一理论", "下一项"}}}
	bounds := map[int]tableSeam{12: seam}
	if err := applyTableSeams([]any{prev, curr}, []int{11, 12}, bounds); err != nil {
		t.Fatal(err)
	}
	if got := List(List(prev["rows"])[0])[1]; got != "Start of insight." {
		t.Fatal(got)
	}
	if got := List(List(curr["rows"])[0])[1]; got != "Previously omitted conclusion." {
		t.Fatal(got)
	}
	if len(List(curr["rows"])) != 2 || prev["rows_zh"] != nil || curr["rows_zh"] != nil {
		t.Fatal("stale translation or wrong rows")
	}
	if err := applyTableSeams([]any{prev, curr}, []int{11, 12}, bounds); err != nil || len(List(curr["rows"])) != 2 {
		t.Fatal("retry changed ownership", err)
	}
	curr["rows_zh"] = []any{[]any{"前景理论（续）", ""}, []any{"下一理论", "下一项"}}
	if err := validateSeamTranslations([]any{curr}, []int{12}, bounds); err == nil {
		t.Fatal("empty continuation translation accepted")
	}
	if err := applyTableSeams(nil, []int{12}, bounds); err == nil {
		t.Fatal("missing table accepted")
	}
}

func TestContinuedTableReadAndRetranslate(t *testing.T) {
	w := workspace(t, Object{"translation": Object{"en_pages": []any{2}}, "blocks": []any{Object{
		"id": "t2", "type": "table", "page": 2, "caption_en": "Table 3 (continued)", "caption_zh": "表三（续）", "head": []any{[]any{"Theory", "Insights"}}, "head_zh": []any{[]any{"理论", "启示"}}, "rows": []any{[]any{"Next", "New insight"}},
	}}})
	dir := filepath.Join(w.Root, "extract")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(page int, caption string, lines [][]string) {
		t.Helper()
		var boxes [][]any
		for row, cells := range lines {
			y := .1 + float64(row)*.022
			for c, v := range cells {
				if v != "" {
					x := .1 + float64(c)*.42
					boxes = append(boxes, []any{v, x, y, x + .02, y + .012}, []any{" ", 0, 0, 0, 0})
				}
			}
		}
		path := filepath.Join(dir, fmt.Sprintf("page-%03d", page))
		data, _ := json.Marshal(boxes)
		if err := os.WriteFile(path+".chars.json", data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+".txt", []byte(caption+"\n\nTheory    Insights\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	header := []string{"Theory", "Insights"}
	write(1, "Table 3", [][]string{header, {"Prospect", "Opening."}})
	write(2, "Table 3 (continued)", [][]string{header, {"", "Conclusion."}, {"Next", "New insight"}})
	old := Run
	defer func() { Run = old }()
	want := [][]string{{"前景（续）", "结论。"}, {"接下来", "新观点"}}
	Run = func(_ context.Context, _ Object, prompt, _ string, _ []string) (string, Object, error) {
		if !strings.Contains(prompt, "Conclusion.") {
			t.Fatal("missing continued source in prompt")
		}
		return `{"zh":{"t2#rows":[["前景（续）","结论。"],["接下来","新观点"]]}}`, nil, nil
	}
	if err := oneBatch(context.Background(), w, Object{}, []int{2}, false, Object{}, func(Object) {}); err != nil {
		t.Fatal(err)
	}
	verify := func() {
		p, _ := w.Load("paper")
		b := Obj(List(p["blocks"])[0])
		if b["id"] != "t2" || Str(List(List(b["rows"])[0])[0]) != "Prospect (continued)" {
			t.Fatal(b)
		}
		raw, _ := json.Marshal(b["rows_zh"])
		var zh [][]string
		json.Unmarshal(raw, &zh)
		if !reflect.DeepEqual(zh, want) {
			t.Fatal(zh)
		}
	}
	verify()
	if err := w.Update("paper", func(p Object) error {
		b := Obj(List(p["blocks"])[0])
		b["rows"] = List(b["rows"])[1:]
		b["rows_zh"] = List(b["rows_zh"])[1:]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	Run = func(_ context.Context, _ Object, prompt, _ string, _ []string) (string, Object, error) {
		if !strings.Contains(prompt, "Conclusion.") {
			t.Fatal("whole-table retry used truncated cached rows")
		}
		return `{"caption":"表三（续）","head":[["理论","启示"]],"rows":[["前景（续）","结论。"],["接下来","新观点"]]}`, nil, nil
	}
	if err := Retranslate(context.Background(), w, Object{}, "t2#table", ""); err != nil {
		t.Fatal(err)
	}
	verify()
	write(2, "Table 4 (continued)", [][]string{header, {"", "Conclusion."}, {"Next", "New insight"}})
	if len(tableSeams(w.Root, []int{2})) != 0 {
		t.Fatal("joined unrelated table numbers")
	}
}

func TestStripContinuedSuffixPreventsDoubleContinuedLabel(t *testing.T) {
	seam := tableSeam{
		number:    "1",
		nextLabel: "Next theory",
		labels:    []string{"Theory", "Insights"},
		tail:      []string{"Prospect Theory (continued)", "Middle of insight."},
		carry:     []string{"", "Final part of insight."},
	}
	curr := Object{
		"type":       "table",
		"page":       9,
		"caption_en": "Table 1 (continued)",
		"head":       []any{[]any{"Theory", "Insights"}},
		"rows":       []any{[]any{"Next theory", "Next insight."}},
	}
	if err := applyTableSeams([]any{curr}, []int{9}, map[int]tableSeam{9: seam}); err != nil {
		t.Fatal(err)
	}
	if got := Str(List(List(curr["rows"])[0])[0]); got != "Prospect Theory (continued)" {
		t.Fatalf("expected single continued suffix, got %q", got)
	}
}

func TestFormattedTableNumberDisambiguatesSameHeader(t *testing.T) {
	head := []any{[]any{"A", "B"}}
	first := Object{"type": "table", "page": 4, "head": head, "caption_en": "**Table 1** (continued)", "id": "a"}
	second := Object{"type": "table", "page": 4, "head": head, "caption_en": "**Table 2**", "id": "b"}
	b, err := seamBlock([]any{first, second}, 4, tableSeam{number: "1", labels: []string{"A", "B"}})
	if err != nil || b["id"] != "a" {
		t.Fatal(b, err)
	}
}
