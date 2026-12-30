package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"sentry-adapter/internal/dingtalk"
)

// Keep paragraph breaks even when the bot renders single line feeds as spaces.
func (r annoResponse) markdownReply(steps []string) string {
	var title string
	switch r.Basis {
	case "description":
		title = "🔍 **初判方向：" + briefField(r.Category, 16) + "**（仅依据描述）"
	case "code":
		title = "🔍 **初判方向：" + briefField(r.Category, 16) + "**（参考源码，现场待核实）"
	case "sentry":
		title = "🔍 **Sentry 关联异常**"
		if r.Category != "" && r.Category != "无法判定" {
			title = "🔍 **问题类型：" + briefField(r.Category, 16) + "**"
		}
	default:
		return "🔍 **信息不足**\n\n**请补充**\n\n" + briefField(r.NextStep, 60)
	}

	confidence := "**置信度：** " + r.Confidence
	if r.ConfidenceScore != nil {
		confidence += fmt.Sprintf("（%d/100）", *r.ConfidenceScore)
	}
	blocks := []string{title, "**问题分析**", briefField(r.Analysis, 160), confidence}
	if actions := briefActions(steps); len(actions) > 0 {
		blocks = append(blocks, "**建议排查**")
		for i, action := range actions {
			blocks = append(blocks, fmt.Sprintf("%d. %s", i+1, action))
		}
	}
	if r.SentryURL != "" {
		blocks = append(blocks, dingtalk.IssueLink(r.SentryURL))
	}
	return strings.Join(blocks, "\n\n")
}

var actionNumber = regexp.MustCompile(`^(?:[0-9]{1,2}[、)）]|[0-9]{1,2}\.\s+|[-*•]\s+)\s*`)

func briefActions(steps []string) []string {
	var actions []string
	for _, step := range steps {
		// Legacy prompts sometimes combine all checks into one paragraph.
		clean := strings.ReplaceAll(dingtalk.PlainText(step), "；", "。")
		for part := range strings.SplitAfterSeq(clean, "。") {
			part = actionNumber.ReplaceAllString(strings.TrimSpace(part), "")
			action := briefField(part, 36)
			if action == "" || action == "。" || slices.Contains(actions, action) {
				continue
			}
			actions = append(actions, action)
			if len(actions) == 3 {
				return actions
			}
		}
	}
	return actions
}

// Prefer a complete sentence. Truncation affects only the group preview.
func briefField(value string, limit int) string {
	if runes := []rune(value); len(runes) > limit {
		value = strings.TrimRight(string(runes[:limit-1]), " ，、；：") + "…"
		for i := limit - 1; i >= 0; i-- {
			if strings.ContainsRune("。！？", runes[i]) {
				value = string(runes[:i+1])
				break
			}
		}
	}
	return dingtalk.EscapeMarkdown(value)
}
