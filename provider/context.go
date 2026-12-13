package provider

import "strings"

// ModelContextWindow returns a best-effort max context size (tokens) for known
// model families, or 0 when unknown.
func ModelContextWindow(model string) int {
	m := strings.ToLower(model)
	switch {
	case m == "gpt-6-sol":
		return 1_050_000
	case strings.Contains(m, "gpt-5.6"):
		return 372000
	case strings.Contains(m, "gpt-5"):
		return 272000
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "gpt-4.1"):
		return 128000
	case strings.Contains(m, "o1"), strings.Contains(m, "o3"):
		return 200000
	case strings.Contains(m, "llama-3.1"), strings.Contains(m, "llama-3.3"):
		return 128000
	case strings.Contains(m, "claude"):
		return 200000
	default:
		return 0
	}
}
