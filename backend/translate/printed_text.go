package translate

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

func sourceTexts(b Object) []string {
	switch b["type"] {
	case "list":
		var parts []string
		for _, raw := range List(b["items"]) {
			parts = append(parts, Str(Obj(raw)["en"]))
		}
		return parts
	case "table", "figure":
		return []string{Str(b["caption_en"])}
	default:
		return []string{Str(b["en"])}
	}
}

var greek = func() map[string]string {
	names := strings.Fields("alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi pi rho sigma tau upsilon phi chi psi omega Gamma Delta Theta Lambda Xi Pi Sigma Upsilon Phi Psi Omega varepsilon vartheta varpi varrho varsigma varphi")
	symbols := []rune("αβγδϵζηθικλμνξπρστυϕχψωΓΔΘΛΞΠΣΥΦΨΩεϑϖϱςφ")
	result := map[string]string{}
	for i, n := range names {
		result[n] = string(symbols[i])
	}
	return result
}()
var texFont = regexp.MustCompile(`(?s)^\\(?:mathrm|mathit|mathbf|mathsf|mathtt|mathnormal|boldsymbol)\s*\{(.*)\}$`)
var proseEntity = regexp.MustCompile(`&(?:#[0-9]+|#x[0-9a-fA-F]+|[A-Za-z][A-Za-z0-9]+);`)

func symbol(raw string, width int) string {
	tex := strings.TrimSpace(raw[width : len(raw)-width])
	for {
		m := texFont.FindStringSubmatch(tex)
		if m == nil {
			break
		}
		tex = strings.TrimSpace(m[1])
	}
	if strings.HasPrefix(tex, "\\") {
		if s := greek[tex[1:]]; s != "" {
			return s
		}
	}
	if len(tex) == 1 && (tex[0] >= 'A' && tex[0] <= 'Z' || tex[0] >= 'a' && tex[0] <= 'z') {
		return tex
	}
	return raw
}

var inlineStart = regexp.MustCompile("\x60+|\\$\\$?|" + `\\[\[(]|\[`)

func comparisonText(b Object) string {
	fragments := sourceTexts(b)
	for i, s := range fragments {
		var out strings.Builder
		start := 0
		for cursor := 0; cursor < len(s); {
			loc := inlineStart.FindStringIndex(s[cursor:])
			if loc == nil {
				break
			}
			at, end := cursor+loc[0], cursor+loc[1]
			cursor = end
			if at > 0 && s[at-1] == '\\' {
				continue
			}
			token := s[at:end]
			var printed string
			if token == "[" {
				m := markdownLinkTextRE.FindStringSubmatchIndex(s[at:])
				if m == nil || m[0] != 0 {
					continue
				}
				end = at + m[1]
				printed = s[at+m[2] : at+m[3]]
			} else {
				closing := token
				if token == `\(` {
					closing = `\)`
				}
				if token == `\[` {
					closing = `\]`
				}
				closeAt := end
				for {
					j := strings.Index(s[closeAt:], closing)
					if j < 0 {
						closeAt = -1
						break
					}
					closeAt += j
					if s[closeAt-1] != '\\' && (token[0] != '`' || ((s[closeAt-1] != '`') && (closeAt+len(closing) == len(s) || s[closeAt+len(closing)] != '`'))) {
						break
					}
					closeAt += len(closing)
				}
				if closeAt < 0 {
					continue
				}
				end = closeAt + len(closing)
				printed = s[at:end]
				if token[0] != '`' {
					printed = symbol(printed, len(token))
				}
			}
			out.WriteString(proseEntity.ReplaceAllStringFunc(s[start:at], html.UnescapeString))
			out.WriteString(printed)
			cursor = end
			start = end
		}
		out.WriteString(proseEntity.ReplaceAllStringFunc(s[start:], html.UnescapeString))
		fragments[i] = out.String()
	}
	return strings.Join(fragments, " ")
}

var printedWord = regexp.MustCompile(`(\S+)[^\S\n]*(\n?)`)

func afterPrintedText(source, printed string, inline bool) string {
	title := compactBoundary(printed)
	prefix := ""
	for _, m := range printedWord.FindAllStringSubmatchIndex(source, -1) {
		prefix += compactBoundary(source[m[2]:m[3]])
		if !strings.HasPrefix(title, prefix) {
			break
		}
		if title == prefix && (inline || m[5] > m[4] || m[1] == len(source)) {
			return source[m[1]:]
		}
	}
	return source
}
func afterPrintedBlocks(source string, blocks []Object, captions bool) (string, string) {
	last := ""
	for _, b := range blocks {
		num := ""
		if b["num"] != nil {
			num = fmt.Sprint(b["num"])
		}
		kind := Str(b["type"])
		printed := comparisonText(b)
		switch {
		case kind == "heading" && Str(b["en"]) != "":
			printed = strings.TrimSpace(num + " " + printed)
			if Bool(b["appendix"]) && strings.HasPrefix(strings.ToLower(source), "appendix ") && !strings.HasPrefix(strings.ToLower(printed), "appendix") {
				printed = "Appendix " + printed
			}
		case captions && (kind == "table" || kind == "figure") && printed != "":
			if !strings.ContainsAny(lastRunes(strings.TrimSpace(printed), 1), ".!?。") {
				continue
			}
			label := "Table"
			if kind == "figure" {
				label = `Fig(?:ure)?\.?`
			}
			marker := regexp.MustCompile(`(?i)^(?:` + label + `)\s+` + regexp.QuoteMeta(num) + `(?:[.:](?:\s+|$)|\s+)+`)
			if prefix := marker.FindString(source); num != "" && prefix != "" {
				printed = prefix + marker.ReplaceAllString(printed, "")
			} else if !regexp.MustCompile(`(?i)^(?:` + label + `)\s`).MatchString(printed) {
				continue
			}
		default:
			continue
		}
		if rest := afterPrintedText(source, printed, num != ""); rest != source {
			source = rest
			last = kind
		}
	}
	return source, last
}
