package provider

import "testing"

func TestModelContextWindow(t *testing.T) {
	cases := map[string]int{
		"gpt-5.5":                  272000,
		"gpt-4o":                   128000,
		"meta-llama/llama-3.3-70b": 128000,
		"claude-sonnet":            200000,
		"some-unknown-model":       0,
	}
	for model, want := range cases {
		if got := ModelContextWindow(model); got != want {
			t.Errorf("ModelContextWindow(%q) = %d, want %d", model, got, want)
		}
	}
}
