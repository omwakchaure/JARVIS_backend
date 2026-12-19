// Package connectors pulls open roles from public job APIs:
//   - company job boards (ATS) — Greenhouse (public and key-free);
//   - keyword job feeds — Remotive, Arbeitnow, Remote OK, Jobicy, Himalayas (no key) and
//     Adzuna, Jooble, JSearch (LinkedIn/Naukri/Indeed via Google Jobs), Findwork (free keys) — see feeds.go.
package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Job struct {
	ExternalID     string
	Title          string
	Location       string
	EmploymentType string
	Description    string
	URL            string
	PostedAt       *time.Time
}

type Source struct {
	Provider string `json:"provider"` // greenhouse
	Token    string `json:"token"`
}

var ErrUnknownProvider = errors.New("careers URL is not a supported job board (Greenhouse)")

// Providers lists the company job boards Detect understands.
var Providers = []string{"greenhouse"}

// Detect works out the ATS provider and board token from a careers page URL.
func Detect(careersURL string) (Source, error) {
	raw := strings.TrimSpace(careersURL)
	if raw == "" {
		return Source{}, ErrUnknownProvider
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Source{}, ErrUnknownProvider
	}
	host := strings.ToLower(u.Host)
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	first := ""
	if len(parts) > 0 {
		first = parts[0]
	}
	switch {
	case host == "boards.greenhouse.io" || host == "job-boards.greenhouse.io" || host == "boards-api.greenhouse.io":
		if t := u.Query().Get("for"); t != "" { // boards.greenhouse.io/embed/job_board?for=x
			return Source{"greenhouse", t}, nil
		}
		if host == "boards-api.greenhouse.io" && len(parts) >= 3 {
			return Source{"greenhouse", parts[2]}, nil
		}
		if first != "" && first != "embed" {
			return Source{"greenhouse", first}, nil
		}
	}
	return Source{}, ErrUnknownProvider
}

type Fetcher struct {
	HTTP *http.Client
	Keys Keys // optional API keys for the keyed job feeds
}

func NewFetcher(keys Keys) *Fetcher {
	return &Fetcher{HTTP: &http.Client{Timeout: 30 * time.Second}, Keys: keys}
}

func (f *Fetcher) Fetch(ctx context.Context, src Source) ([]Job, error) {
	switch src.Provider {
	case "greenhouse":
		return f.greenhouse(ctx, src.Token)
	}
	return nil, ErrUnknownProvider
}

func (f *Fetcher) getJSON(ctx context.Context, endpoint string, out any) error {
	return f.doJSON(ctx, http.MethodGet, endpoint, nil, nil, out)
}

func (f *Fetcher) doJSON(ctx context.Context, method, endpoint string, body any, headers map[string]string, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid request URL")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "jarvis-job-assistant/1.0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := f.HTTP.Do(req)
	for try := 1; err != nil && try <= 2 && ctx.Err() == nil; try++ { // slow or dropped connections
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(try) * 500 * time.Millisecond):
		}
		req.Body = io.NopCloser(bytes.NewReader(payload))
		resp, err = f.HTTP.Do(req)
	}
	if err != nil {
		// Never return the raw error: it contains the full URL, which can include an API key.
		return networkError(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("not found (HTTP 404) — check the URL or board name")
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("access denied (HTTP %d) — check the API key", resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("rate limited (HTTP 429) — try again later or check your plan's quota")
	case resp.StatusCode >= 300:
		return fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 50<<20)).Decode(out); err != nil {
		var ne net.Error
		if errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) {
			return networkError(err)
		}
		return errors.New("sent a response JARVIS couldn't read")
	}
	return nil
}

func networkError(err error) error {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return errors.New("took too long to respond — try again in a moment")
	}
	return errors.New("couldn't connect — check your internet and try again")
}

func joinNonEmpty(sep string, parts ...string) string {
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			clean = append(clean, part)
		}
	}
	return strings.Join(clean, sep)
}

func parseTime(v string) *time.Time {
	if v == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z0700", "2006-01-02 15:04:05 MST", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}

var (
	tagRe       = regexp.MustCompile(`(?s)<[^>]*>`)
	blockTagRe  = regexp.MustCompile(`(?i)<\s*(?:br|/p|/h\d|/div|/ul|/ol)[^>]*>`)
	liTagRe     = regexp.MustCompile(`(?i)<\s*li[^>]*>`)
	multiNL     = regexp.MustCompile(`\n\s*\n\s*\n+`)
	multiSpaces = regexp.MustCompile(`[ \t]+`)
)

// StripHTML converts an HTML job description into readable plain text.
func StripHTML(s string) string {
	s = liTagRe.ReplaceAllString(s, "\n• ")
	s = blockTagRe.ReplaceAllString(s, "\n")
	s = tagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = multiSpaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(multiNL.ReplaceAllString(s, "\n\n"))
}
