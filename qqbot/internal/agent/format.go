package agent

import (
	"regexp"
	"strings"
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
)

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
