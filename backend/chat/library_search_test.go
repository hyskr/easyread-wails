package chat

import "testing"

func TestPassageRankingChineseAndDiversity(t *testing.T) {
	rows := []passage{{M{"paper": "a", "anchor": "a1", "text": "机器学习研究"}, searchTerms("机器学习研究")}, {M{"paper": "a", "anchor": "a2"}, searchTerms("机器学习")}, {M{"paper": "b", "anchor": "b1"}, searchTerms("机器学习的方法")}}
	got := rankPassages(rows, "机器学习")
	if len(got) != 3 || obj(got[0])["paper"] == obj(got[1])["paper"] {
		t.Fatalf("%v", got)
	}
	if len(rankPassages(rows, "unrelated")) != 0 {
		t.Fatal("unrelated result")
	}
}

func TestPaperPassagesIndexesTableCellsAndFigureText(t *testing.T) {
	paper := M{
		"blocks": []any{
			M{
				"id":         "t1",
				"type":       "table",
				"caption_en": "Table 1.",
				"caption_zh": "表 1。",
				"head":       []any{[]any{"Architecture", "Throughput"}},
				"rows":       []any{[]any{"FlashTransformer", "420 tok/s"}},
				"head_zh":    []any{[]any{"架构", "吞吐量"}},
				"rows_zh":    []any{[]any{"闪存变换器", "420 tok/s"}},
			},
			M{
				"id":         "f1",
				"type":       "figure",
				"caption_en": "Figure 1.",
				"image_en":   "Sparse Routing Gate",
				"image_zh":   "稀疏路由门控",
			},
		},
	}
	reader := M{"edits": M{"t1#caption": M{"zh": "表 1（修订）"}}}
	ps := paperPassages("p1", paper, reader)
	if len(rankPassages(ps, "FlashTransformer")) == 0 || len(rankPassages(ps, "闪存变换器")) == 0 {
		t.Fatalf("expected table cells indexed in %#v", ps)
	}
	if len(rankPassages(ps, "稀疏路由门控")) == 0 || len(rankPassages(ps, "Routing")) == 0 {
		t.Fatalf("expected figure image text indexed in %#v", ps)
	}
	if len(rankPassages(ps, "修订")) == 0 {
		t.Fatalf("expected caption edit indexed in %#v", ps)
	}
}
