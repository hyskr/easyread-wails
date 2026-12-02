package translate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hyskr/easyread/backend/store"
)

func TestTodoEmitsHeadAndRowsIndependentlyAndSkipsNumericRows(t *testing.T) {
	blocks := []any{
		Object{
			"id":         "t1",
			"type":       "table",
			"page":       1,
			"caption_en": "Table 1.",
			"caption_zh": "表 1。",
			"head":       []any{[]any{"Method", "Acc (%)"}},
			"rows":       []any{[]any{"Baseline", "81.2"}, []any{"Ours", "92.5"}},
		},
		Object{
			"id":   "t2",
			"type": "table",
			"page": 1,
			"head": []any{[]any{"Column A", "Score"}},
			"rows": []any{[]any{"1", "95.2%"}, []any{"1e-5", "$x_1$"}},
		},
	}
	todo := Todo(blocks, false)
	if todo["t1#caption"] != nil {
		t.Fatalf("translated caption unexpectedly queued: %#v", todo)
	}
	if todo["t1#head"] == nil || todo["t1#rows"] == nil {
		t.Fatalf("missing table head/rows keys: %#v", todo)
	}
	if todo["t2#head"] == nil {
		t.Fatalf("expected t2#head: %#v", todo)
	}
	if todo["t2#rows"] != nil {
		t.Fatalf("numeric/math-only rows unexpectedly queued: %#v", todo)
	}
}

func TestFillPopulatesTableHeadAndRowsAndRetriesMismatch(t *testing.T) {
	w := workspace(t, Object{
		"meta":        Object{"page_count": 1},
		"translation": Object{"done_pages": []int{1}, "en_pages": []int{1}},
		"blocks": []any{
			Object{
				"id":         "t1",
				"type":       "table",
				"page":       1,
				"caption_en": "Table 1: Summary.",
				"head":       []any{[]any{"Method", "Acc"}},
				"rows":       []any{[]any{"Baseline model", "80.1"}, []any{"Ours ($x_1$)", "91.4"}},
			},
		},
	})
	base, _ := w.Load("paper")
	todo := Todo(List(base["blocks"]), false)

	// Shape mismatch on rows should leave page 1 in en_pages and return an omitted-keys error.
	badData := Object{
		"zh": Object{
			"t1#caption": "表 1：总结。",
			"t1#head":    []any{[]any{"方法", "准确率"}},
			"t1#rows":    []any{[]any{"仅一行"}},
		},
	}
	if err := Fill(w, badData, base, todo, []int{1}); err == nil {
		t.Fatal("expected error for mismatched rows shape")
	}
	pBad, _ := w.Load("paper")
	if !contains(ints(Obj(pBad["translation"])["en_pages"]), 1) {
		t.Fatalf("page 1 left en_pages despite incomplete rows: %#v", pBad["translation"])
	}

	// Retry filling the remaining rows key succeeds cleanly.
	base2, _ := w.Load("paper")
	todo2 := Todo(List(base2["blocks"]), false)
	if todo2["t1#head"] != nil || todo2["t1#rows"] == nil {
		t.Fatalf("unexpected retry todo: %#v", todo2)
	}
	goodData := Object{
		"zh": Object{
			"t1#rows": []any{[]any{"基线。‖模型", "80.1"}, []any{"本文方法 ($x_1$)", "91.4"}},
		},
	}
	if err := Fill(w, goodData, base2, todo2, []int{1}); err != nil {
		t.Fatal(err)
	}
	pGood, _ := w.Load("paper")
	b := Obj(List(pGood["blocks"])[0])
	if contains(ints(Obj(pGood["translation"])["en_pages"]), 1) {
		t.Fatalf("page 1 still in en_pages after full table fill: %#v", pGood["translation"])
	}
	if Str(List(List(b["head"])[0])[0]) != "Method" || Str(List(List(b["head_zh"])[0])[0]) != "方法" {
		t.Fatalf("unexpected head/head_zh: %#v", b)
	}
	if Str(List(List(b["rows_zh"])[0])[0]) != "基线。模型" {
		t.Fatalf("sentence marker leaked into rows_zh: %#v", b["rows_zh"])
	}
}

func TestOneBatchBackfillsMissingTableFields(t *testing.T) {
	w := workspace(t, Object{"meta": Object{"page_count": 1}, "blocks": []any{}})
	_ = os.MkdirAll(filepath.Join(w.Root, "extract"), 0700)
	_ = os.WriteFile(filepath.Join(w.Root, "extract", "page-001.txt"), []byte("Table 1 results"), 0600)

	old := Run
	defer func() { Run = old }()
	calls := 0
	Run = func(ctx context.Context, cfg Object, prompt, cwd string, images []string) (string, Object, error) {
		calls++
		if calls == 1 {
			return `{"blocks":[{"id":"t1","type":"table","page":1,"head":[["Method","Score"]],"rows":[["Baseline","1.0"]],"caption_en":"Table 1.","caption_zh":"表 1。"}]}`, nil, nil
		}
		if !strings.Contains(prompt, `"t1#head"`) || !strings.Contains(prompt, `"t1#rows"`) {
			t.Fatalf("expected missing table keys in follow-up prompt, got: %s", prompt)
		}
		return `{"zh":{"t1#head":[["方法","分数"]],"t1#rows":[["基线","1.0"]]}}`, nil, nil
	}
	if err := onePage(context.Background(), w, Object{}, 1, false, func(Object) {}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 calls (initial + table backfill), got %d", calls)
	}
	p, _ := w.Load("paper")
	b := Obj(List(p["blocks"])[0])
	if Str(List(List(b["head_zh"])[0])[0]) != "方法" || Str(List(List(b["rows_zh"])[0])[0]) != "基线" {
		t.Fatalf("missing translated matrices: %#v", b)
	}
}

func TestRetranslateWholeTableHeadAndRows(t *testing.T) {
	w := workspace(t, Object{
		"meta": Object{"page_count": 1, "target": "zh"},
		"blocks": []any{
			Object{
				"id":         "t1",
				"type":       "table",
				"page":       1,
				"caption_en": "Table 1. Accuracy comparison.",
				"head":       []any{[]any{"Method", "Acc"}},
				"rows":       []any{[]any{"Ours", "95.0"}},
			},
		},
	})
	old := Run
	defer func() { Run = old }()

	Run = func(ctx context.Context, cfg Object, prompt, cwd string, images []string) (string, Object, error) {
		return `{"caption":"表 1. 准确率对比。","head":[["方法","准确率"]],"rows":[["本文方法","95.0"]]}`, nil, nil
	}
	if err := Retranslate(context.Background(), w, Object{}, "t1#table", "更正式"); err != nil {
		t.Fatal(err)
	}
	p, _ := w.Load("paper")
	b := Obj(List(p["blocks"])[0])
	if b["caption_zh"] != "表 1. 准确率对比。" || !reflect.DeepEqual(b["head_zh"], []any{[]any{"方法", "准确率"}}) || !reflect.DeepEqual(b["rows_zh"], []any{[]any{"本文方法", "95.0"}}) {
		t.Fatalf("unexpected whole-table retranslate result: %#v", b)
	}

	// Single field #rows retranslate
	Run = func(ctx context.Context, cfg Object, prompt, cwd string, images []string) (string, Object, error) {
		return `{"zh":[["我们的方法","95.0"]]}`, nil, nil
	}
	if err := Retranslate(context.Background(), w, Object{}, "t1#rows", ""); err != nil {
		t.Fatal(err)
	}
	p, _ = w.Load("paper")
	b = Obj(List(p["blocks"])[0])
	if Str(List(List(b["rows_zh"])[0])[0]) != "我们的方法" {
		t.Fatalf("unexpected rows retranslate result: %#v", b)
	}

	// Concurrent edit during Retranslate must fail cleanly without publishing.
	Run = func(ctx context.Context, cfg Object, prompt, cwd string, images []string) (string, Object, error) {
		_ = w.Update("paper", func(p Object) error {
			Obj(List(p["blocks"])[0])["head_zh"] = []any{[]any{"并发修改", "准确率"}}
			return nil
		})
		return `{"zh":[["过期结果","准确率"]]}`, nil, nil
	}
	if err := Retranslate(context.Background(), w, Object{}, "t1#head", ""); err == nil {
		t.Fatal("expected concurrent edit conflict error")
	}
}

func TestProblemsCatchesTableShapeMismatchAndTermsUnifyHeadRowsZh(t *testing.T) {
	problems := Problems(Object{
		"blocks": []any{
			Object{
				"id":      "t1",
				"type":    "table",
				"head":    []any{[]any{"A", "B"}},
				"head_zh": []any{[]any{"甲"}},
			},
		},
		"zh": Object{
			"t1#rows": "not-a-matrix",
		},
	})
	joined := strings.Join(problems, "\n")
	if !strings.Contains(joined, "table.head_zh shape") || !strings.Contains(joined, "table rows must be a matrix") {
		t.Fatalf("unexpected problems: %#v", problems)
	}

	paper := Object{"glossary": []any{Object{"en": "standard error", "zh": "标准误差"}}}
	data := Object{
		"glossary": []any{Object{"en": "standard error", "zh": "标准误"}},
		"blocks": []any{
			Object{
				"id":      "t1",
				"type":    "table",
				"head":    []any{[]any{"Metric", "standard error"}},
				"head_zh": []any{[]any{"指标", "标准误"}},
				"rows":    []any{[]any{"Ours", "1.0"}},
				"rows_zh": []any{[]any{"本文", "1.0"}},
			},
		},
	}
	UnifyTerms(paper, data)
	blk := Obj(List(data["blocks"])[0])
	if Str(List(List(blk["head"])[0])[1]) != "standard error" {
		t.Fatalf("original head was mutated: %#v", blk["head"])
	}
	if Str(List(List(blk["head_zh"])[0])[1]) != "标准误差" {
		t.Fatalf("head_zh term not unified: %#v", blk["head_zh"])
	}
}

func TestPromptAttachesEveryPageImageInMultiPageBatch(t *testing.T) {
	ws := store.NewWorkspace(t.TempDir())
	_ = os.MkdirAll(filepath.Join(ws.Root, "extract"), 0700)
	_ = os.WriteFile(filepath.Join(ws.Root, "extract", "page-001.jpg"), []byte("1"), 0600)
	_ = os.WriteFile(filepath.Join(ws.Root, "extract", "page-002.png"), []byte("2"), 0600)
	_ = os.WriteFile(filepath.Join(ws.Root, "extract", "page-003.jpg"), []byte("3"), 0600)
	_ = os.WriteFile(filepath.Join(ws.Root, "extract", "page-001.txt"), []byte("p1"), 0600)
	_ = os.WriteFile(filepath.Join(ws.Root, "extract", "page-002.txt"), []byte("p2"), 0600)
	_ = os.WriteFile(filepath.Join(ws.Root, "extract", "page-003.txt"), []byte("p3"), 0600)

	paper := Object{
		"meta": Object{
			"pages": []any{
				Object{"n": 1, "img": "extract/page-001.jpg"},
			},
		},
	}
	cfg := Object{"engine": "openai", "openai": Object{"vision": true}}
	_, images := Prompt(ws, cfg, paper, []int{1, 2, 3}, false, nil)
	raw, _ := json.Marshal(images)
	if len(images) != 3 {
		t.Fatalf("expected 3 attached page images, got %d: %s", len(images), raw)
	}
}
