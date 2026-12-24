package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

type spelling struct{ typed, word string }

// Only use alternatives returned by the scorer. Recheck token boundaries
// against the selected document to preserve original case and spelling.
func (s *session) corrections() (pairs []spelling) {
	for _, candidate := range s.near {
		if len(pairs) >= 4 {
			break
		}
		for _, field := range []string{s.title, s.branch, place(s.cwd), s.prompts, s.replies} {
			if actual := tokenMatch(field, candidate.word); actual != "" {
				pairs = append(pairs, spelling{candidate.typed, actual})
				break
			}
		}
	}
	return
}
func tokenMatch(field, word string) string {
	if i := tokenOffset(field, word); i >= 0 {
		return field[i : i+len(word)]
	}
	return ""
}
func tokenOffset(field, word string) int {
	if word == "" {
		return -1
	}
	start := 0
	for len(field) >= len(word) {
		i := indexFold(bytesOf(field), word)
		if i < 0 {
			break
		}
		end := i + len(word)
		before, _ := utf8.DecodeLastRuneInString(field[:i])
		after, _ := utf8.DecodeRuneInString(field[end:])
		if (!inWord(before) || isCJK(before)) && (!inWord(after) || isCJK(after)) {
			return start + i
		}
		field = field[end:]
		start += end
	}
	return -1
}
func (s *session) semanticNote() string {
	if s.probability == nil {
		return ""
	}
	note := fmt.Sprintf("Jev %.1f%%", *s.probability*100)
	if s.evidence != "" {
		return note + " · 核对引文 “" + s.evidence + "”"
	}
	return note + " · 仅排序，未返回可验证的引文"
}
func verifiedQuote(s *session, sent obj, quote string) string {
	if len(quote) < 3 || len(quote) > 480 || strings.TrimSpace(quote) == "" || strings.Contains(quote, "<redacted>") {
		return ""
	}
	for _, key := range []string{"title", "first", "hit"} {
		val, _ := sent[key].(string)
		if !strings.Contains(val, quote) {
			continue
		}
		if key == "title" && strings.Contains(s.title, quote) || key == "first" && strings.Contains(s.prompts, quote) || key == "hit" && (strings.Contains(s.prompts, quote) || strings.Contains(s.replies, quote)) {
			return quote
		}
	}
	return ""
}
