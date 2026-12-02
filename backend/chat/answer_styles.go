package chat

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/hyskr/easyread/backend/config"
)

const (
	DefaultStyle = "standard"
	Ste100Style  = "ste100"
	XrayStyle    = "xray"
)

var (
	//go:embed styles.json
	styleJSON     []byte
	customStyleRE = regexp.MustCompile(`^custom-[a-zA-Z0-9_-]{1,64}$`)
)

func loadStyleInstructions() map[string]string {
	var styles map[string]string
	_ = json.Unmarshal(styleJSON, &styles)
	if styles == nil {
		return map[string]string{}
	}
	return styles
}

func IsBuiltinStyle(s string) bool {
	return s == DefaultStyle || s == Ste100Style || s == XrayStyle
}

func IsCustomStyleID(s string) bool {
	return customStyleRE.MatchString(s)
}

func ParseAnswerStyle(v any) (string, error) {
	if v == nil {
		return DefaultStyle, nil
	}
	s, ok := v.(string)
	if !ok || (!IsBuiltinStyle(s) && !IsCustomStyleID(s)) {
		return "", errors.New("无效的回答方式")
	}
	return s, nil
}

func replyLanguageName(meta M) string {
	names := map[string]string{
		"zh":      "中文",
		"zh-Hant": "繁体中文（正體中文）",
		"en":      "英文（English）",
		"ja":      "日语（日本語）",
		"ko":      "韩语（한국어）",
		"es":      "西班牙语（Español）",
		"fr":      "法语（Français）",
		"de":      "德语（Deutsch）",
		"it":      "意大利语（Italiano）",
	}
	if target := str(meta["target"]); target != "" {
		if label, ok := names[target]; ok {
			return label
		}
	}
	return "中文"
}

func BuiltinPrompt(style string, meta M) string {
	styles := loadStyleInstructions()
	switch style {
	case Ste100Style:
		if s := styles["STE100_INSTRUCTIONS"]; s != "" {
			return s
		}
		return "只输出中文。借鉴 ASD-STE100 简明技术写作原则，用短句、主动语态、稳定术语；保留条件、数值及不确定性。不声称符合英文标准。"
	case XrayStyle:
		if s := styles["XRAY_INSTRUCTIONS"]; s != "" {
			return s
		}
		return "用中文精读回答。说明作者动机、设计必要性、公式符号与能手算的小例子，核对实验对照。缺失依据明确说论文没有报告。只回答当前问题。"
	default:
		lang := replyLanguageName(meta)
		if s := styles["STANDARD_INSTRUCTIONS"]; s != "" {
			return strings.ReplaceAll(s, "{language}", lang)
		}
		return fmt.Sprintf("用%s，直接回答读者当前的问题。", lang)
	}
}

func BuiltinPrompts(meta M) M {
	return M{
		DefaultStyle: BuiltinPrompt(DefaultStyle, meta),
		Ste100Style:  BuiltinPrompt(Ste100Style, meta),
		XrayStyle:    BuiltinPrompt(XrayStyle, meta),
	}
}

func ValidateAnswerPrompts(settings any) (M, error) {
	m, ok := settings.(map[string]any)
	if !ok || m == nil {
		return nil, errors.New("无效的回答方式")
	}
	rawList, ok := m["templates"].([]any)
	if !ok {
		return nil, errors.New("无效的回答方式")
	}
	templates := []any{}
	ids := map[string]bool{}
	for _, item := range rawList {
		row, ok := item.(map[string]any)
		if !ok || row == nil {
			return nil, errors.New("无效的回答方式")
		}
		id, ok := row["id"].(string)
		if !ok || !IsCustomStyleID(id) || ids[id] {
			return nil, errors.New("无效的回答方式")
		}
		name, nameOK := row["name"].(string)
		promptText, promptOK := row["prompt"].(string)
		if !nameOK || !promptOK || strings.TrimSpace(name) == "" || strings.TrimSpace(promptText) == "" {
			return nil, errors.New("请填写模板名称和提示词")
		}
		ids[id] = true
		templates = append(templates, M{
			"id":     id,
			"name":   strings.TrimSpace(name),
			"prompt": strings.TrimSpace(promptText),
		})
	}
	def, err := ParseAnswerStyle(m["default"])
	if err != nil {
		return nil, err
	}
	if !IsBuiltinStyle(def) && !ids[def] {
		return nil, errors.New("无效的回答方式")
	}
	return M{"templates": templates, "default": def}, nil
}

func SaveAnswerTemplate(cfgMgr *config.Manager, body M) (M, error) {
	action, _ := body["action"].(string)
	if action == "" {
		action = "create"
	}
	id, _ := body["id"].(string)
	if (action != "create" && action != "update" && action != "delete") || !IsCustomStyleID(id) {
		return nil, errors.New("无效的回答方式")
	}
	var row M
	if action != "delete" {
		validated, err := ValidateAnswerPrompts(M{"templates": []any{body}})
		if err != nil {
			return nil, err
		}
		row = obj(arr(validated["templates"])[0])
	}
	return cfgMgr.UpdateAnswerPrompts(func(saved M) (M, error) {
		def := DefaultStyle
		if s, ok := saved["default"].(string); ok && s != "" {
			def = s
		}
		order := []string{}
		entries := map[string]M{}
		for _, item := range arr(saved["templates"]) {
			t := obj(item)
			tid := str(t["id"])
			if tid == "" {
				continue
			}
			if _, exists := entries[tid]; !exists {
				order = append(order, tid)
			}
			entries[tid] = t
		}
		existing, exists := entries[id]
		if action != "delete" && exists && reflect.DeepEqual(existing, row) {
			return saved, nil
		}
		if (action == "create" && exists) || (action == "update" && !exists) {
			return nil, errors.New("模板已变更，请重新打开模板管理")
		}
		if _, hasPrev := body["previous"]; hasPrev && action != "create" {
			if !exists || !reflect.DeepEqual(body["previous"], existing) {
				return nil, errors.New("模板已变更，请重新打开模板管理")
			}
		}
		if action == "delete" {
			if !exists {
				return saved, nil
			}
			delete(entries, id)
			if def == id {
				def = DefaultStyle
			}
		} else {
			if !exists {
				order = append(order, id)
			}
			entries[id] = row
		}
		outTemplates := make([]any, 0, len(order))
		for _, tid := range order {
			if entry, ok := entries[tid]; ok {
				outTemplates = append(outTemplates, entry)
			}
		}
		return M{"templates": outTemplates, "default": def}, nil
	})
}
