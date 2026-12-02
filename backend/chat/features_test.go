package chat

import (
	"context"
	"strings"
	"testing"

	"github.com/hyskr/easyread/backend/config"
)

func TestSaveAnswerTemplateAndCustomPromptStyle(t *testing.T) {
	cfgDir := t.TempDir()
	mgr, err := config.New(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveAnswerTemplate(mgr, M{
		"action": "create",
		"id":     "custom-review",
		"name":   "审稿清单",
		"prompt": "用三条列出方法假设、实验缺陷与改进。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveAnswerTemplate(mgr, M{
		"action": "update",
		"id":     "custom-review",
		"name":   "审稿要点",
		"prompt": "列出实验假设与复现风险。",
	}); err != nil {
		t.Fatal(err)
	}

	ws := workspace(t)
	cfg, err := mgr.Load()
	if err != nil {
		t.Fatal(err)
	}
	out := prompt(ws, nil, M{
		"content":      "总结这篇工作",
		"answer_style": "custom-review",
		"_cfg":         cfg,
	})
	_ = out
	customPrompt := promptWithStyle(ws, nil, M{"content": "总结这篇工作", "answer_style": "custom-review"}, "列出实验假设与复现风险。")
	if !strings.Contains(customPrompt, "列出实验假设与复现风险。") {
		t.Fatalf("expected custom prompt instructions, got: %s", customPrompt)
	}

	if _, err := SaveAnswerTemplate(mgr, M{"action": "delete", "id": "custom-review"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = mgr.Load()
	ap := obj(cfg["answer_prompts"])
	if len(arr(ap["templates"])) != 0 {
		t.Fatalf("expected template deleted, got: %#v", ap)
	}
}

func TestFindSimilarMatchesFiltersAndSuggestsFolder(t *testing.T) {
	old := SimilarRun
	defer func() { SimilarRun = old }()
	SimilarRun = func(ctx context.Context, cfg M, prompt, work string, images []string) (string, M, error) {
		return `{"matches":["p2"],"suggested_folder":"Diffusion Distillation"}`, nil, nil
	}
	matches, folder, err := FindSimilarMatches(
		context.Background(),
		M{"engine": "codex", "codex": M{}},
		M{"title": "Seed Paper"},
		"focus on distillation",
		map[string]M{"p2": {"title": "Related Work"}, "p3": {"title": "Unrelated"}},
		[]string{"Diffusion Distillation"},
		true,
		"en",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0] != "p2" || folder != "Diffusion Distillation" {
		t.Fatalf("unexpected result: matches=%v folder=%q", matches, folder)
	}
}

func TestBlockTextIncludesTableTranslationsAndFigureText(t *testing.T) {
	tab := M{
		"type":       "table",
		"caption_en": "Table 1.",
		"head":       []any{[]any{"Method", "Acc"}},
		"rows":       []any{[]any{"Ours", "95%"}},
		"head_zh":    []any{[]any{"方法", "准确率"}},
		"rows_zh":    []any{[]any{"本文方法", "95%"}},
	}
	txt := blockText(tab)
	for _, want := range []string{"Method | Acc", "Ours | 95%", "方法 | 准确率", "本文方法 | 95%"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("blockText missing %q in:\n%s", want, txt)
		}
	}
	fig := M{
		"type":       "figure",
		"caption_en": "Figure 1.",
		"image_en":   "Input Encoder",
		"image_zh":   "输入编码器",
	}
	ftxt := blockText(fig)
	if !strings.Contains(ftxt, "Input Encoder") || !strings.Contains(ftxt, "输入编码器") {
		t.Fatalf("blockText missing figure text: %s", ftxt)
	}
}
