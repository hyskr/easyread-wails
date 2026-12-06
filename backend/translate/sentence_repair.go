package translate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/hyskr/easyread/backend/engines"
	"github.com/hyskr/easyread/backend/pdf"
	"github.com/hyskr/easyread/backend/store"
)

type sentencePart struct{ en, zh string }

var zhStop = regexp.MustCompile(`[。！？]+[”’」』）]*`)

func blockParts(block Object) []sentencePart {
	en, zh := Str(block["en"]), Str(block["zh"])
	if !ValidAlignment(en, zh, block["sents"]) {
		cuts := englishSentenceCuts(en)
		stops := englishSentenceCuts(zh)
		for _, m := range zhStop.FindAllStringIndex(zh, -1) {
			if strings.TrimSpace(zh[m[1]:]) != "" {
				stops = append(stops, utf8.RuneCountInString(zh[:m[1]]))
			}
		}
		stops = unique(stops)
		if len(cuts) == 1 && len(stops) == 1 && strings.ContainsAny(lastRunes(strings.TrimRight(zh, " ”’」』）"), 1), ".!?。！？") {
			a, b := []rune(en), []rune(zh)
			return []sentencePart{{string(a[:cuts[0]]), string(b[:stops[0]])}, {string(a[cuts[0]:]), string(b[stops[0]:])}}
		}
		return []sentencePart{{en, zh}}
	}
	a, b := utf16.Encode([]rune(en)), utf16.Encode([]rune(zh))
	start, end := 0, 0
	var parts []sentencePart
	var pairs [][]int
	if stored, ok := block["sents"].([][]int); ok {
		pairs = stored
	} else {
		for _, raw := range List(block["sents"]) {
			pairs = append(pairs, ints(raw))
		}
	}
	for _, pair := range pairs {
		parts = append(parts, sentencePart{string(utf16.Decode(a[start:pair[0]])), string(utf16.Decode(b[end:pair[1]]))})
		start, end = pair[0], pair[1]
	}
	return parts
}
func writeBlockParts(block Object, parts []sentencePart) {
	en, zh := "", ""
	var pairs [][]int
	aligned := len(parts) > 1
	for _, p := range parts {
		en = strings.TrimLeftFunc(en+p.en, unicode.IsSpace)
		zh = strings.TrimLeftFunc(zh+p.zh, unicode.IsSpace)
		pairs = append(pairs, []int{u16(en), u16(zh)})
		aligned = aligned && strings.TrimSpace(p.en) != "" && strings.TrimSpace(p.zh) != ""
	}
	block["en"] = en
	if _, ok := block["zh"]; ok || zh != "" {
		block["zh"] = zh
	}
	delete(block, "sents")
	if aligned {
		block["sents"] = pairs
	}
}
func boundaryID(page int, phrase string) string {
	digest := sha256.Sum256([]byte(phrase))
	return fmt.Sprintf("boundary-%d-%x", page, digest[:6])
}

var uncertain = errors.New("cannot align cross-page sentence with its translation")

func proseBlock(b Object) bool {
	return b["type"] == "para" && (Str(b["role"]) == "" || b["role"] == "abstract")
}
func insertPosition(right []any, f BoundaryFinding) (int, error) {
	printed, key := compactBoundary(f.Printed), compactBoundary(f.Phrase)
	start := strings.Index(printed, key)
	if start < 0 {
		return 0, uncertain
	}
	after := start + len(key)
	slot := -1
	for i, raw := range right {
		text := compactBoundary(comparisonText(Obj(raw)))
		anchor := firstRunes(text, 64)
		if anchor == "" || strings.Count(printed, anchor) != 1 {
			continue
		}
		pos := strings.Index(printed, anchor)
		if pos >= after {
			return i, nil
		}
		if pos+len(text) <= start && strings.HasPrefix(printed[pos:], text) {
			slot = i + 1
		} else {
			return 0, uncertain
		}
	}
	if slot < 0 {
		return 0, uncertain
	}
	return slot, nil
}

type translateSentence func(source, context string) (string, error)

func completeSentence(last Object, f BoundaryFinding, translate translateSentence, existing string) error {
	first, _ := utf8.DecodeRuneInString(f.Phrase)
	if !proseBlock(last) || !unicode.IsLower(first) {
		return uncertain
	}
	parts := blockParts(last)
	p := &parts[len(parts)-1]
	en, zh := p.en, p.zh
	if !strings.HasSuffix(compactBoundary(en), lastRunes(compactBoundary(f.LeftSource), 24)) || sentenceEnd(strings.TrimSpace(en)) {
		return uncertain
	}
	join := " "
	if strings.HasSuffix(en, "-") {
		join = ""
	}
	cuts := englishSentenceCuts(en)
	if zh != "" && (existing != "" || len(cuts) > 0) {
		addition := existing
		if addition == "" {
			context := fmt.Sprintf("前半句原文（仅供理解）：%s\n已有译文结尾：%s\n只翻译下面缺少的后半句，使它能接在已有译文后面。\n", strings.TrimSpace(string([]rune(en)[cuts[len(cuts)-1]:])), lastRunes(zh, 160))
			var err error
			addition, err = translate(f.Phrase, context)
			if err != nil {
				return err
			}
		}
		if addition != "" {
			if zh[len(zh)-1] < utf8.RuneSelf && addition[0] < utf8.RuneSelf {
				zh += " "
			}
			zh += addition
		}
	} else {
		translated, err := translate(strings.TrimSpace(en)+join+f.Phrase, "")
		if err != nil {
			return err
		}
		zh = zh[:len(zh)-len(strings.TrimLeftFunc(zh, unicode.IsSpace))] + translated
	}
	p.en = en + join + f.Phrase
	p.zh = zh
	writeBlockParts(last, parts)
	return nil
}

func repairFinding(pair []any, paper Object, f BoundaryFinding, translate translateSentence) ([]any, error) {
	split := 0
	var last Object
	for split < len(pair) {
		b := Obj(pair[split])
		if Num(b["page"]) >= f.Page {
			break
		}
		if Str(b["role"]) == "" || proseBlock(b) {
			last = b
		}
		split++
	}
	right := pair[split:]
	key := compactBoundary(f.Phrase)
	id := boundaryID(f.Page, f.Phrase)
	newID := func() bool {
		for _, raw := range List(paper["blocks"]) {
			if Obj(raw)["id"] == id {
				return false
			}
		}
		return true
	}
	if f.Copies > 0 {
		original := ints(Obj(paper["translation"])["en_pages"])
		if contains(original, f.Page) != contains(original, f.Page-1) {
			return nil, uncertain
		}
		ownerStart, ownerEnd, otherStart, otherEnd := 0, split, split, len(pair)
		if f.Independent {
			ownerStart, ownerEnd, otherStart, otherEnd = otherStart, otherEnd, ownerStart, ownerEnd
		}
		onSide := func(start, end int) bool {
			for _, raw := range pair[start:end] {
				if strings.Contains(compactBoundary(comparisonText(Obj(raw))), key) {
					return true
				}
			}
			return false
		}
		kept := onSide(ownerStart, ownerEnd)
		other := onSide(otherStart, otherEnd)
		begin, end := ownerStart, ownerEnd
		if other {
			begin, end = otherStart, otherEnd
		}
		ownerText := map[string]bool{}
		for _, raw := range pair[ownerStart:ownerEnd] {
			b := Obj(raw)
			if proseBlock(b) {
				for _, p := range blockParts(b) {
					ownerText[strings.TrimSpace(p.en)] = true
				}
			}
		}
		for i := end - 1; i >= begin; i-- {
			b := Obj(pair[i])
			if !proseBlock(b) {
				continue
			}
			parts := blockParts(b)
			for j := len(parts) - 1; j >= 0; j-- {
				part := parts[j]
				text := strings.TrimSpace(part.en)
				if text != f.Phrase && !(other && strings.HasSuffix(text, f.Phrase) && ownerText[text]) {
					continue
				}
				if !kept && f.Independent {
					slot, err := insertPosition(right, f)
					if err != nil {
						return nil, err
					}
					if len(parts) == 1 {
						pair = slices.Delete(pair, i, i+1)
						b["page"] = f.Page
						return slices.Insert(pair, split-1+slot, any(b)), nil
					}
					if !newID() {
						return nil, uncertain
					}
					moved := Object{"id": id, "type": "para", "page": f.Page, "en": text}
					if zh := strings.TrimSpace(part.zh); zh != "" {
						moved["zh"] = zh
					}
					pair = slices.Insert(pair, split+slot, any(moved))
				} else if !kept {
					if err := completeSentence(last, f, translate, strings.TrimSpace(part.zh)); err != nil {
						return nil, err
					}
				}
				parts = slices.Delete(parts, j, j+1)
				if len(parts) == 0 {
					pair = slices.Delete(pair, i, i+1)
				} else {
					writeBlockParts(b, parts)
				}
				return pair, nil
			}
		}
		return nil, uncertain
	}
	words := strings.Fields(f.Phrase)
	var stored []string
	for _, raw := range pair {
		stored = append(stored, compactBoundary(comparisonText(Obj(raw))))
	}
	text := strings.Join(stored, " ")
	window := max(4, len(words)/2)
	if len(words) >= 5 {
		for i := 0; i+window <= len(words); i++ {
			if strings.Contains(text, compactBoundary(strings.Join(words[i:i+window], " "))) {
				return nil, uncertain
			}
		}
	}
	if !f.Independent {
		return pair, completeSentence(last, f, translate, "")
	}
	slot, err := insertPosition(right, f)
	if err != nil {
		return nil, err
	}
	if !newID() {
		return nil, uncertain
	}
	zh, err := translate(f.Phrase, "")
	if err != nil {
		return nil, err
	}
	block := Object{"id": id, "type": "para", "page": f.Page, "en": f.Phrase}
	if zh != "" {
		block["zh"] = zh
	}
	return slices.Insert(pair, split+slot, any(block)), nil
}

func isProtected(ws *store.Workspace, ids map[string]bool) (bool, error) {
	r, err := ws.Load("reader")
	if err != nil {
		return false, err
	}
	for key := range Obj(r["edits"]) {
		id, _, _ := strings.Cut(key, "#")
		if ids[id] {
			return true, nil
		}
	}
	for _, raw := range Obj(r["notes"]) {
		n := Obj(raw)
		if !Bool(n["deleted"]) && ids[Str(n["anchor"])] {
			return true, nil
		}
	}
	d, err := ws.Load("discussion")
	if err != nil {
		return false, err
	}
	for _, raw := range List(d["entries"]) {
		if ids[Str(Obj(raw)["anchor"])] {
			return true, nil
		}
	}
	return false, nil
}
func addBoundaryReview(ws *store.Workspace, page int, phrase string, pair []any) error {
	var anchor any
	for _, raw := range pair {
		b := Obj(raw)
		if Num(b["page"]) == page {
			anchor = b["id"]
			break
		}
	}
	id := boundaryID(page, phrase) + "-check"
	return ws.Update("discussion", func(d Object) error {
		entries := List(d["entries"])
		for _, raw := range entries {
			if Obj(raw)["id"] == id {
				return nil
			}
		}
		d["entries"] = append(entries, Object{"id": id, "anchor": anchor, "kind": "check", "by": "translator", "at": store.Now(), "title": "跨页原文待核对", "body": fmt.Sprintf("请对照原文第 %d 页的开头：%s", page, phrase)})
		return nil
	})
}
func adjacentBlocks(p Object, page int) []any {
	var pair []any
	for _, raw := range List(p["blocks"]) {
		n := Num(Obj(raw)["page"])
		if n == page || n == page-1 {
			pair = append(pair, raw)
		}
	}
	return pair
}
func applySentenceRepair(ws *store.Workspace, page int, pair, updated []any) error {
	byID := map[string]Object{}
	for _, raw := range updated {
		b := Obj(raw)
		byID[Str(b["id"])] = b
	}
	touched := map[string]bool{}
	for _, raw := range pair {
		b := Obj(raw)
		id := Str(b["id"])
		if !reflect.DeepEqual(b, byID[id]) {
			touched[id] = true
		}
	}
	return ws.Update("paper", func(p Object) error {
		if !reflect.DeepEqual(adjacentBlocks(p, page), pair) {
			return errors.New("正文已变更，请重试单句补译")
		}
		protected, err := isProtected(ws, touched)
		if err != nil {
			return err
		}
		if protected {
			return uncertain
		}
		all := List(p["blocks"])
		for i, raw := range all {
			if Obj(raw)["id"] == Obj(pair[0])["id"] {
				if i+len(pair) > len(all) || !reflect.DeepEqual(all[i:i+len(pair)], pair) {
					return uncertain
				}
				p["blocks"] = slices.Replace(all, i, i+len(pair), updated...)
				return nil
			}
		}
		return uncertain
	})
}

func settleOpening(ctx context.Context, ws *store.Workspace, cfg, paper Object, page int, quota string, usage func(Object)) (Object, bool, error) {
	pair := adjacentBlocks(paper, page)
	pages := []int{page - 1, page}
	if displacedHeading(ws, pages, pair, page) > 0 {
		if err := addBoundaryReview(ws, page, "分页处的章节标题和后续正文", pair); err != nil {
			return paper, false, err
		}
	}
	findings := boundaryFindings(ws, pages, pair, List(paper["references"]), page, paper, true)
	changed := false
	for _, f := range findings {
		if ctx.Err() != nil {
			return paper, changed, ctx.Err()
		}
		translate := func(source, context string) (string, error) {
			owner := page
			if !f.Independent {
				owner--
			}
			if contains(ints(Obj(paper["translation"])["en_pages"]), owner) {
				return "", nil
			}
			if quota != "" {
				return "", errors.New(quota)
			}
			prompt := fmt.Sprintf("把这一句译成%s。保留原文中的数学和引用。只输出 JSON 对象，zh 字段为译文。\n", Targets[Target(Obj(paper["meta"]), cfg)])
			for _, key := range []string{"translation_prompt", "translation_instructions", "translation_extra"} {
				if s := Str(cfg[key]); s != "" {
					prompt += s + "\n"
				}
			}
			raw, u, err := Run(ctx, cfg, prompt+context+"待译原文：\n"+source, ws.Root, nil)
			if u != nil && usage != nil {
				usage(u)
			}
			if err != nil {
				return "", err
			}
			data, err := ParseJSON(raw)
			if err != nil {
				return "", err
			}
			zh := strings.TrimSpace(Str(data["zh"]))
			if zh == "" {
				return "", errors.New("单句补译未返回译文")
			}
			return zh, nil
		}
		copied := make([]any, len(pair))
		for i, raw := range pair {
			copied[i] = clone(Obj(raw))
		}
		updated, err := repairFinding(copied, paper, f, translate)
		if ctx.Err() != nil {
			return paper, changed, ctx.Err()
		}
		if err == nil {
			err = applySentenceRepair(ws, page, pair, updated)
		}
		if errors.Is(err, uncertain) {
			err = addBoundaryReview(ws, page, f.Phrase, pair)
		} else if err == nil {
			changed = true
			var current Object
			current, err = ws.Load("paper")
			if err == nil {
				paper = current
				pair = adjacentBlocks(paper, page)
			}
		}
		if err != nil {
			return paper, changed, err
		}
	}
	return paper, changed, nil
}

// SettleBoundaries reconciles only pending openings. A failed model request
// leaves the body and its pending edge available for a sentence-only retry.
func SettleBoundaries(ctx context.Context, ws *store.Workspace, cfg Object, edges []int, quota string, usage func(Object)) (Object, error) {
	paper, err := ws.Load("paper")
	if err != nil {
		return nil, err
	}
	pending := ints(Obj(paper["translation"])["boundary_pending"])
	failed := Object{}
	settled := map[int][]any{}
	changed := false
	for _, page := range unique(edges) {
		if ctx.Err() != nil {
			return failed, ctx.Err()
		}
		if !contains(pending, page) {
			continue
		}
		var edited bool
		paper, edited, err = settleOpening(ctx, ws, cfg, paper, page, quota, usage)
		if edited {
			changed = true
			if _, ok := settled[page-1]; ok {
				settled[page-1] = adjacentBlocks(paper, page-1)
			}
		}
		if ctx.Err() != nil {
			return failed, ctx.Err()
		}
		if err != nil {
			msg := firstRunes(err.Error(), 300)
			failed[strconv.Itoa(page)] = msg
			Journal(ws, fmt.Sprintf("第 %d 页单句补译未完成：%s", page, msg))
			if engines.CannotContinue(err.Error()) {
				quota = err.Error()
			}
			continue
		}
		settled[page] = adjacentBlocks(paper, page)
	}
	if len(settled) > 0 {
		err = ws.Update("paper", func(p Object) error {
			tr := Obj(p["translation"])
			keep, starts := []int{}, []int{}
			for _, n := range ints(tr["boundary_pending"]) {
				if pair, ok := settled[n]; ok && reflect.DeepEqual(adjacentBlocks(p, n), pair) {
					continue
				}
				keep = append(keep, n)
				if contains(ints(tr["boundary_starts"]), n) {
					starts = append(starts, n)
				}
			}
			tr["boundary_pending"] = unique(keep)
			tr["boundary_starts"] = unique(starts)
			return nil
		})
		if err != nil {
			return failed, err
		}
	}
	if changed {
		if err := pdf.RefreshLayout(ctx, ws); err != nil {
			Journal(ws, "Sentence repair layout: "+err.Error())
		}
	}
	return failed, nil
}
