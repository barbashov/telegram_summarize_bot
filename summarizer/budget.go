package summarizer

import (
	"sort"
	"unicode/utf8"

	"telegram_summarize_bot/db"
	"telegram_summarize_bot/provider"
)

func (s *Summarizer) WithContextWindow(tokens int) *Summarizer {
	if tokens <= 0 {
		tokens = provider.ModelContextWindow(s.model)
	}
	s.contextWindow = tokens
	return s
}

// Use one unit per rune plus framing overhead. This is a conservative
// planning estimate for ordinary prose, not a model-specific tokenizer.
func promptCost(system, user string, output int) int {
	return utf8.RuneCountInString(system) + utf8.RuneCountInString(user) + output + 128
}

// Fit whole messages, including image descriptions and quoted ancestors,
// leaving room for the second-stage instructions, topic titles and output.
func (s *Summarizer) fitBatch(messages []db.Message, topics int, instructions string, images map[int64][]string) []db.Message {
	if s.contextWindow <= 0 {
		return messages
	}
	system := buildTopicSummarySystemPrompt(instructions)
	fits := func(n int) bool {
		prompt := s.buildClusteringPrompt(messages[:n], topics, images)
		reserve := max(finalMaxTokens, 300+12*n) + min(topics, n)*100 + 512
		return promptCost(system, prompt, reserve) <= s.contextWindow
	}
	if fits(len(messages)) {
		return messages
	}
	count := sort.Search(len(messages), func(i int) bool { return !fits(i + 1) })
	return messages[:count]
}
