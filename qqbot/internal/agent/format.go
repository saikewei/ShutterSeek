package agent

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	reMDLink       = regexp.MustCompile(`\[([^\]\n]+)\]\(([^)\s\n]+)\)`)
	reMDBold       = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	reMDUnderBold  = regexp.MustCompile(`__([^_\n]+)__`)
	reMDItalic     = regexp.MustCompile(`\*([^*\s\n][^*\n]*?)\*`)
	reMDInlineCode = regexp.MustCompile("`([^`\n]+)`")
	reMDHeading    = regexp.MustCompile(`^\s*#{1,6}\s+`)
	reMDBullet     = regexp.MustCompile(`^\s*[-*]\s+`)
	reMDMultiNL    = regexp.MustCompile(`\n{3,}`)

	rePhotoDeliveryClaim = regexp.MustCompile(
		`(?:给你|帮你|为你|直接给你|特意给你|已经给你|这就给你|先给你)(?:挑了|选了|找了|翻了|发了|发送了|准备了|安排了|配了)` +
			`|(?:挑了|选了|找了|翻了|挑出|选出|找出|发了|发送了)\s*[0-9一二两三四五六七八九十几]+\s*张` +
			`|(?:这|以下|下面)\s*[0-9一二两三四五六七八九十几]+\s*张(?:照片|图|人像|风景|抓拍|特写|近照)` +
			`|(?:这就发给你|发过去啦|发给你啦|已发给你|已经发给你|发出来啦|先发这几张)`,
	)
)

// looksLikeUndeliveredPhotoReply detects replies that claim photos were picked or sent.
func looksLikeUndeliveredPhotoReply(reply string) bool {
	s := strings.TrimSpace(reply)
	if s == "" {
		return false
	}
	matches := rePhotoDeliveryClaim.FindAllStringIndex(s, -1)
	for _, m := range matches {
		start := m[0]
		if start > 0 {
			prev, _ := utf8.DecodeLastRuneInString(s[:start])
			if prev == '没' || prev == '未' || prev == '不' || prev == '无' {
				continue
			}
		}
		return true
	}
	return false
}

// stripMarkdown removes common Markdown formatting so replies render cleanly as plain text in QQ.
func stripMarkdown(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = reMDLink.ReplaceAllString(s, "$1")
	s = reMDInlineCode.ReplaceAllString(s, "$1")
	s = reMDBold.ReplaceAllString(s, "$1")
	s = reMDUnderBold.ReplaceAllString(s, "$1")
	s = reMDItalic.ReplaceAllString(s, "$1")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			continue
		}
		line = reMDHeading.ReplaceAllString(line, "")
		line = reMDBullet.ReplaceAllString(line, "· ")
		out = append(out, line)
	}

	cleaned := strings.Join(out, "\n")
	cleaned = reMDMultiNL.ReplaceAllString(cleaned, "\n\n")
	return strings.TrimSpace(cleaned)
}
