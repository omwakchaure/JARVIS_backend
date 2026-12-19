// Package ai calls any OpenAI-compatible chat completions API. Free options:
//   - Groq:   AI_BASE_URL=https://api.groq.com/openai/v1  AI_MODEL=llama-3.3-70b-versatile
//   - Gemini: AI_BASE_URL=https://generativelanguage.googleapis.com/v1beta/openai  AI_MODEL=gemini-2.0-flash
//   - Ollama: AI_BASE_URL=http://localhost:11434/v1  AI_MODEL=llama3.1 (no key needed)
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var ErrNotConfigured = errors.New("AI is not configured: set AI_BASE_URL and AI_MODEL (and AI_API_KEY) in backend/.env")

type Client struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
}

func New(baseURL, apiKey, model string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, Model: model, HTTP: &http.Client{Timeout: 90 * time.Second}}
}

func (c *Client) Enabled() bool { return c != nil && c.BaseURL != "" && c.Model != "" }

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (c *Client) Chat(ctx context.Context, system, user string) (string, error) {
	if !c.Enabled() {
		return "", ErrNotConfigured
	}
	body, _ := json.Marshal(map[string]any{
		"model":       c.Model,
		"temperature": 0.3,
		"messages":    []message{{"system", system}, {"user", user}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("AI request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("AI provider returned %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	var out struct {
		Choices []struct {
			Message message `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return "", fmt.Errorf("unexpected AI response: %s", truncate(string(raw), 300))
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

const reviewSystem = `You are a senior tech recruiter and resume coach. Be specific, direct and practical.
Respond in Markdown with these sections: "## Verdict" (2 sentences), "## Top strengths" (bullets),
"## Biggest fixes" (ordered by impact), "## Rewritten bullets" (rewrite 3-5 weak bullets from the resume with
metrics placeholders like [X%] where numbers are unknown), and "## Keywords to add".`

// ReviewResume asks the model for a coaching review, optionally against a target job.
func (c *Client) ReviewResume(ctx context.Context, resumeText, jobText string) (string, error) {
	prompt := "RESUME:\n" + truncate(resumeText, 14000)
	if strings.TrimSpace(jobText) != "" {
		prompt += "\n\nTARGET JOB DESCRIPTION (tailor the review to it):\n" + truncate(jobText, 6000)
	}
	return c.Chat(ctx, reviewSystem, prompt)
}

const coverSystem = `You write concise, genuine cover letters for software engineers. 180-250 words, no clichés,
no placeholders except [Hiring Manager] if no name is known. Reference 2-3 concrete achievements from the resume
that match the job. Plain text only.`

func (c *Client) CoverLetter(ctx context.Context, resumeText, jobText string) (string, error) {
	return c.Chat(ctx, coverSystem, "RESUME:\n"+truncate(resumeText, 12000)+"\n\nJOB:\n"+truncate(jobText, 6000))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
