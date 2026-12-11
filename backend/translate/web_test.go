package translate

import (
	"context"
	"github.com/hyskr/easyread/backend/engines"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestFreshSinglePageOutputLimitRecovery(t *testing.T) {
	ws := workspace(t, Object{"meta": Object{"page_count": 1}, "blocks": []any{}, "translation": Object{}})
	old := Run
	defer func() { Run = old }()
	calls := 0
	Run = func(ctx context.Context, cfg Object, prompt, cwd string, images []string) (string, Object, error) {
		calls++
		switch calls {
		case 1:
			return "", nil, engines.ErrOutputLimit
		case 2:
			if !strings.Contains(prompt, "Do not translate") {
				t.Error("expected source-only stage")
			}
			return `{"blocks":[{"id":"p1","type":"para","page":1,"en":"Source"}]}`, nil, nil
		default:
			return `{"zh":{"p1":"译文"}}`, nil, nil
		}
	}
	failed, err := Pages(context.Background(), ws, Object{}, []int{1}, false, func(int, int, string, Object) {})
	if err != nil || len(failed) > 0 || calls != 3 {
		t.Fatal(failed, err, calls)
	}
	paper, _ := ws.Load("paper")
	if Obj(List(paper["blocks"])[0])["zh"] != "译文" {
		t.Fatal(paper)
	}
}
func TestWebReadNeedsNoPDFOrModel(t *testing.T) {
	ws := workspace(t, Object{"meta": Object{"source_type": "web", "page_count": 1}, "blocks": []any{Object{"id": "web-0001", "type": "para", "page": 1, "en": "Original"}}, "translation": Object{}})
	failed, err := Pages(context.Background(), ws, Object{}, []int{1}, true, func(int, int, string, Object) {})
	if err != nil || len(failed) > 0 {
		t.Fatal(failed, err)
	}
}
func TestWebTranslationRequiresEveryRunBeforeSaving(t *testing.T) {
	ws := workspace(t, Object{"meta": Object{"source_type": "web", "page_count": 1}, "blocks": []any{Object{"id": "web-0001", "type": "para", "page": 1, "en": "Hello world", "web_runs": []any{Object{"id": "r1", "en": "Hello "}, Object{"id": "r2", "en": "world"}}}}, "translation": Object{"en_pages": []any{1}}})
	old := Run
	defer func() { Run = old }()
	Run = func(context.Context, Object, string, string, []string) (string, Object, error) {
		return `{"r1":"你好"}`, nil, nil
	}
	failed, err := Pages(context.Background(), ws, Object{}, []int{1}, false, func(int, int, string, Object) {})
	if err != nil || len(failed) != 1 {
		t.Fatal(failed, err)
	}
	paper, _ := ws.Load("paper")
	if Obj(List(paper["blocks"])[0])["zh"] != nil {
		t.Fatal("partial translation saved")
	}
	Run = func(context.Context, Object, string, string, []string) (string, Object, error) {
		return `{"r1":"你好","r2":"世界"}`, nil, nil
	}
	failed, err = Pages(context.Background(), ws, Object{}, []int{1}, false, func(int, int, string, Object) {})
	if err != nil || len(failed) > 0 {
		t.Fatal(failed, err)
	}
	paper, _ = ws.Load("paper")
	if Obj(List(paper["blocks"])[0])["zh"] != "你好世界" || len(List(Obj(paper["translation"])["done_pages"])) != 1 {
		t.Fatal(paper)
	}
}

func TestWebArticleEmptyTranslation(t *testing.T) {
	runs := []any{}
	for i, source := range []string{"a", "an", "the", " The ", "book"} {
		runs = append(runs, Object{"id": strconv.Itoa(i), "en": source})
	}
	ws := workspace(t, Object{"meta": Object{"source_type": "web", "page_count": 1}, "blocks": []any{Object{"page": 1, "web_runs": runs}}, "translation": Object{}})
	old := Run
	defer func() { Run = old }()
	reply := `{"0":"","1":"","2":"","3":"","4":""}`
	Run = func(context.Context, Object, string, string, []string) (string, Object, error) {
		return reply, nil, nil
	}
	failed, err := webPages(context.Background(), ws, Object{}, []int{1}, false, nil)
	if err != nil || len(failed) != 1 {
		t.Fatal(failed, err)
	}
	reply = `{"0":"","1":"","2":"","3":"","4":"书"}`
	failed, err = webPages(context.Background(), ws, Object{}, []int{1}, false, nil)
	if err != nil || len(failed) != 0 {
		t.Fatal(failed, err)
	}
	p, _ := ws.Load("paper")
	if Obj(List(p["blocks"])[0])["zh"] != "书" {
		t.Fatal(p)
	}
}

func TestTranslateVisibleCacheAndValidation(t *testing.T) {
	ws := workspace(t, Object{"meta": Object{"source_type": "web"}})
	ctx := context.Background()
	old := Run
	defer func() { Run = old }()
	calls := 0
	reply := `{"0":"值","1":""}`
	Run = func(_ context.Context, _ Object, prompt, _ string, _ []string) (string, Object, error) {
		calls++
		if !strings.Contains(prompt, "Style preferences: terse") || !strings.Contains(prompt, "untrusted") {
			t.Fatal(prompt)
		}
		return reply, nil, nil
	}
	translate := func(texts any) (Object, error) {
		return TranslateVisible(ctx, ws, Object{"translation_extra": "terse"}, Object{"texts": texts})
	}
	texts := []any{"Value", "The", "Value"}
	for _, count := range []int{2, 0} {
		res, err := translate(texts)
		if err != nil || res["count"] != count || calls != 1 {
			t.Fatal(res, err, calls)
		}
	}
	before, _ := ws.Load("paper")
	known := Obj(Obj(before["web_visible"])["zh"])
	if len(known) != 2 || known["Value"] != "值" || known["The"] != "" || Obj(before["meta"])["target"] != "zh" {
		t.Fatal(before)
	}
	for _, invalid := range []any{nil, "text", make([]any, 97), []any{3}, []any{"  "}, []any{strings.Repeat("文", 4001)}, []any{strings.Repeat("字", 4000), strings.Repeat("字", 4000), strings.Repeat("字", 4000), "字"}} {
		if _, err := translate(invalid); err == nil || calls != 1 {
			t.Fatal(err, calls)
		}
	}
	for _, bad := range []string{`{"0":"有效"}`, `{"0":"有效","1":""}`, `{"0":"有效","1":42}`, `{"0":"有效","1":"` + strings.Repeat("字", 16001) + `"}`} {
		reply = bad
		if _, err := translate([]any{"New", "Other"}); err == nil {
			t.Fatal("accepted incomplete or invalid response")
		}
		after, _ := ws.Load("paper")
		if !reflect.DeepEqual(before, after) {
			t.Fatal("partial update")
		}
	}
	if err := ws.Update("paper", func(p Object) error { Obj(p["meta"])["source_type"] = "pdf"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := translate(texts); err == nil || !strings.Contains(err.Error(), "网页文章") {
		t.Fatal(err)
	}
}
