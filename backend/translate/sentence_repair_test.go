package translate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hyskr/easyread/backend/store"
)

const priorText = "The previous experiment ended before the weekend."
const openingText = "A second experiment measured the effect of temperature."
const laterText = "The samples were collected from the same location."

func para(id string, page int, en, zh string) Object {
	return Object{"id": id, "page": page, "type": "para", "en": en, "zh": zh}
}
func repairFixture(t *testing.T, left, right string, blocks ...Object) *store.Workspace {
	t.Helper()
	ws := workspace(t, Object{"meta": Object{"page_count": 2}, "translation": Object{"done_pages": []int{1, 2}, "boundary_pending": []int{2}, "boundary_starts": []int{2}}, "blocks": blocks})
	for i, s := range []string{left, right} {
		writePrintedPage(t, ws, i+1, s)
	}
	return ws
}
func writePrintedPage(t *testing.T, ws *store.Workspace, page int, source string) {
	t.Helper()
	dir := filepath.Join(ws.Root, "extract")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("page-%03d.txt", page)), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestBoundaryRepairAcrossContinuedTable(t *testing.T) {
	for _, scenario := range []string{"caption", "previous-table"} {
		t.Run(scenario, func(t *testing.T) {
			table := Object{"id": "t2", "page": 2, "type": "table", "rows": [][]string{{"outcome", "high"}}, "rows_zh": [][]string{{"结果", "高"}}}
			left := para("p1", 1, priorText, "前文。")
			right := openingText + "\n" + laterText
			if scenario == "caption" {
				right = openingText + "\nTable 2 (continued)\nOutcome  Value"
			} else {
				left = clone(table)
				left["id"] = "t1"
				left["page"] = 1
			}
			ws := repairFixture(t, priorText, right, left, table, para("p2", 2, laterText, "取样。"))
			before, _ := ws.Load("paper")
			old := Run
			defer func() { Run = old }()
			Run = func(context.Context, Object, string, string, []string) (string, Object, error) {
				t.Fatal("model called for a continued table")
				return "", nil, nil
			}
			failures, err := SettleBoundaries(context.Background(), ws, Object{}, []int{2}, "", nil)
			p, _ := ws.Load("paper")
			d, _ := ws.Load("discussion")
			if err != nil || len(failures) != 0 || !reflect.DeepEqual(before["blocks"], p["blocks"]) || len(List(d["entries"])) != 0 || len(ints(Obj(p["translation"])["boundary_pending"])) != 0 {
				t.Fatal(p, d, failures, err)
			}
		})
	}
}

func TestRepairMissingSentenceAndGuardConcurrentEdit(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(fmt.Sprint(edit), func(t *testing.T) {
			ws := repairFixture(t, priorText, openingText+"\n"+laterText, para("a", 1, priorText, "前文。"), para("b", 2, laterText, "后文。"))
			old := Run
			defer func() { Run = old }()
			calls := 0
			Run = func(_ context.Context, _ Object, prompt, _ string, images []string) (string, Object, error) {
				calls++
				if !strings.Contains(prompt, openingText) || strings.Contains(prompt, laterText) || len(images) > 0 {
					t.Fatal(prompt)
				}
				if edit {
					if err := ws.Update("paper", func(p Object) error { Obj(List(p["blocks"])[1])["zh"] = "并发改译"; return nil }); err != nil {
						t.Fatal(err)
					}
				}
				return `{"zh":"补齐了这一句。"}`, nil, nil
			}
			failed, err := SettleBoundaries(context.Background(), ws, Object{}, []int{2}, "", nil)
			paper, _ := ws.Load("paper")
			blocks := List(paper["blocks"])
			pending := ints(Obj(paper["translation"])["boundary_pending"])
			if err != nil || calls != 1 {
				t.Fatal(err, calls)
			}
			if edit {
				if len(failed) != 1 || len(pending) != 1 || Obj(blocks[1])["zh"] != "并发改译" {
					t.Fatal(failed, paper)
				}
			} else if len(failed) != 0 || len(pending) != 0 || len(blocks) != 3 || Obj(blocks[1])["en"] != openingText || Obj(blocks[1])["zh"] != "补齐了这一句。" {
				t.Fatal(failed, paper)
			}
		})
	}
}
func TestRepairDuplicateHonorsReaderAndDiscussion(t *testing.T) {
	for _, protection := range []string{"none", "edit", "note", "discussion"} {
		t.Run(protection, func(t *testing.T) {
			ws := repairFixture(t, priorText, openingText+"\n"+laterText, para("a", 1, priorText, "前文。"), para("b", 2, openingText, "原译。"), para("extra", 2, openingText, "重复。"), para("c", 2, laterText, "后文。"))
			switch protection {
			case "edit":
				ws.Write("reader", Object{"edits": Object{"extra#zh": "修改"}})
			case "note":
				ws.Write("reader", Object{"notes": Object{"n": Object{"anchor": "extra"}}})
			case "discussion":
				ws.Write("discussion", Object{"entries": []Object{{"anchor": "extra", "kind": "question"}}})
			}
			failed, err := SettleBoundaries(context.Background(), ws, Object{}, []int{2}, "no model expected", nil)
			paper, _ := ws.Load("paper")
			d, _ := ws.Load("discussion")
			reviews := 0
			for _, raw := range List(d["entries"]) {
				if Obj(raw)["kind"] == "check" {
					reviews++
				}
			}
			want := 3
			if protection != "none" {
				want = 4
			}
			if len(failed) != 0 || err != nil || len(List(paper["blocks"])) != want || reviews != want-3 {
				t.Fatal(paper, d, failed, err)
			}
		})
	}
}
func TestSentenceQuotaPropagatesAcrossPendingOpenings(t *testing.T) {
	middle := "The remaining samples traveled to the second laboratory."
	ws := repairFixture(t, priorText, openingText+"\n"+middle, para("a", 1, priorText, "前文。"), para("b", 2, middle, "第二页。"), para("c", 3, laterText, "第三页。"))
	if err := ws.Update("paper", func(p Object) error { Obj(p["translation"])["boundary_pending"] = []int{2, 3}; return nil }); err != nil {
		t.Fatal(err)
	}
	writePrintedPage(t, ws, 3, "We measured another independent group this morning.\n"+laterText)
	calls := 0
	old := Run
	defer func() { Run = old }()
	Run = func(context.Context, Object, string, string, []string) (string, Object, error) {
		calls++
		return "", nil, errors.New("usage limit")
	}
	failed, pages, err := PagesWithRepair(context.Background(), ws, Object{}, nil, []int{2, 3}, false, func(int, int, string, Object) {})
	if err != nil || calls != 1 || fmt.Sprint(pages) != "[2 3]" || failed["2"] != "usage limit" || failed["3"] != "usage limit" {
		t.Fatal(calls, pages, failed, err)
	}
}
func TestSentenceOwnershipAndIncrementalRepair(t *testing.T) {
	left, tail := "We collected the samples", "before sunset."
	first := "All labels were recorded before departure."
	second := "We also measured the temperature at the station."
	ws := repairFixture(t, left, strings.Join([]string{tail, first, second, laterText}, "\n"), para("a", 1, left+" "+tail, "前文。"), para("b", 2, laterText, "后文。"))
	calls := 0
	old := Run
	defer func() { Run = old }()
	Run = func(_ context.Context, _ Object, prompt, _ string, _ []string) (string, Object, error) {
		calls++
		if calls == 1 && !strings.Contains(prompt, first) || calls > 1 && !strings.Contains(prompt, second) {
			t.Fatal(prompt)
		}
		if calls == 2 {
			return "{}", nil, nil
		}
		return `{"zh":"译文。"}`, nil, nil
	}
	for i := 0; i < 2; i++ {
		failed, err := SettleBoundaries(context.Background(), ws, Object{}, []int{2}, "", nil)
		if err != nil || len(failed) != 1-i {
			t.Fatal(failed, err)
		}
	}
	p, _ := ws.Load("paper")
	b := List(p["blocks"])
	if calls != 3 || len(b) != 4 || Obj(b[1])["en"] != first || Obj(b[2])["en"] != second {
		t.Fatal(calls, p)
	}
}

func TestPagesSaveBatchBeforeRepairOrQuotaFailure(t *testing.T) {
	ws := workspace(t, Object{"meta": Object{"page_count": 2}, "blocks": []any{}, "translation": Object{}})
	writePrintedPage(t, ws, 1, priorText)
	writePrintedPage(t, ws, 2, openingText+"\n"+laterText)
	old := Run
	defer func() { Run = old }()
	calls := 0
	Run = func(_ context.Context, _ Object, prompt, _ string, images []string) (string, Object, error) {
		calls++
		if strings.Contains(prompt, "待译原文：") {
			p, err := ws.Load("paper")
			if err != nil || len(List(p["blocks"])) != 2 || fmt.Sprint(Obj(p["translation"])["done_pages"]) != "[1 2]" {
				t.Error(p, err)
			}
			return "", nil, errors.New("API HTTP 402: balance exhausted")
		}
		return fmt.Sprintf(`{"blocks":[{"id":"a","page":1,"type":"para","en":%q,"zh":"前文。"},{"id":"b","page":2,"type":"para","en":%q,"zh":"后文。"}]}`, priorText, laterText), nil, nil
	}
	failed, repair, err := PagesWithRepair(context.Background(), ws, Object{"batch_pages": 2, "concurrency": 1}, []int{1, 2}, nil, false, func(int, int, string, Object) {})
	p, _ := ws.Load("paper")
	if err != nil || calls != 2 || len(failed) != 1 || fmt.Sprint(repair) != "[2]" || fmt.Sprint(Obj(p["translation"])["boundary_pending"]) != "[2]" {
		t.Fatal(calls, p, repair, failed, err)
	}
}

func TestBoundaryOwnershipFollowsWhichPagesWereSavedTogether(t *testing.T) {
	p := Object{"meta": Object{"page_count": 4}, "translation": Object{}}
	markPages(p, []int{2, 3}, false, true)
	markPages(p, []int{1, 4}, false, true)
	progress := Obj(p["translation"])
	if fmt.Sprint(progress["boundary_pending"]) != "[2 3 4]" || fmt.Sprint(progress["boundary_starts"]) != "[2 4]" {
		t.Fatal(progress)
	}
	markPages(p, []int{1, 2}, false, true)
	if fmt.Sprint(progress["boundary_starts"]) != "[3 4]" {
		t.Fatal(progress)
	}
}
