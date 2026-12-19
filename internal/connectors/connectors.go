// Package connectors pulls open roles from public job APIs:
//   - company job boards (ATS) — Greenhouse, Lever, Ashby, SmartRecruiters, Workable,
//     Recruitee and Breezy — all public and key-free (this file + ats_more.go);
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
	"strconv"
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
	Provider string `json:"provider"` // greenhouse | lever | lever-eu | ashby | smartrecruiters | workable | recruitee | breezy
	Token    string `json:"token"`
}

var ErrUnknownProvider = errors.New("careers URL is not a supported job board (Greenhouse, Lever, Ashby, SmartRecruiters, Workable, Recruitee, Breezy)")

// Providers lists the company job boards Detect understands.
var Providers = []string{"greenhouse", "lever", "ashby", "smartrecruiters", "workable", "recruitee", "breezy"}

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
	case strings.HasSuffix(host, "greenhouse.io"):
		if t := u.Query().Get("for"); t != "" { // boards.greenhouse.io/embed/job_board?for=x
			return Source{"greenhouse", t}, nil
		}
		if host == "boards-api.greenhouse.io" && len(parts) >= 3 {
			return Source{"greenhouse", parts[2]}, nil
		}
		if first != "" && first != "embed" {
			return Source{"greenhouse", first}, nil
		}
	case strings.HasSuffix(host, "lever.co"):
		if first != "" {
			if strings.Contains(host, ".eu.") {
				return Source{"lever-eu", first}, nil
			}
			return Source{"lever", first}, nil
		}
	case strings.HasSuffix(host, "ashbyhq.com"):
		if first != "" {
			return Source{"ashby", first}, nil
		}
	case strings.HasSuffix(host, "smartrecruiters.com"):
		if first != "" {
			return Source{"smartrecruiters", first}, nil
		}
	case host == "apply.workable.com" || host == "jobs.workable.com":
		if first == "api" && len(parts) >= 5 { // apply.workable.com/api/v1/widget/accounts/<sub>
			return Source{"workable", parts[4]}, nil
		}
		if first != "" && first != "j" {
			return Source{"workable", first}, nil
		}
	case strings.HasSuffix(host, ".workable.com"):
		return Source{"workable", subdomain(host, ".workable.com")}, nil
	case strings.HasSuffix(host, ".recruitee.com"):
		return Source{"recruitee", subdomain(host, ".recruitee.com")}, nil
	case strings.HasSuffix(host, ".breezy.hr"):
		return Source{"breezy", subdomain(host, ".breezy.hr")}, nil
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

func subdomain(host, suffix string) string {
	return strings.TrimPrefix(strings.TrimSuffix(host, suffix), "www.")
}

func (f *Fetcher) Fetch(ctx context.Context, src Source) ([]Job, error) {
	switch src.Provider {
	case "greenhouse":
		return f.greenhouse(ctx, src.Token)
	case "lever":
		return f.lever(ctx, "https://api.lever.co", src.Token)
	case "lever-eu":
		return f.lever(ctx, "https://api.eu.lever.co", src.Token)
	case "ashby":
		return f.ashby(ctx, src.Token)
	case "smartrecruiters":
		return f.smartrecruiters(ctx, src.Token)
	case "workable":
		return f.workable(ctx, src.Token)
	case "recruitee":
		return f.recruitee(ctx, src.Token)
	case "breezy":
		return f.breezy(ctx, src.Token)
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

func (f *Fetcher) greenhouse(ctx context.Context, token string) ([]Job, error) {
	var payload struct {
		Jobs []struct {
			ID          int64  `json:"id"`
			Title       string `json:"title"`
			AbsoluteURL string `json:"absolute_url"`
			UpdatedAt   string `json:"updated_at"`
			FirstPub    string `json:"first_published"`
			Content     string `json:"content"`
			Location    struct {
				Name string `json:"name"`
			} `json:"location"`
		} `json:"jobs"`
	}
	if err := f.getJSON(ctx, "https://boards-api.greenhouse.io/v1/boards/"+url.PathEscape(token)+"/jobs?content=true", &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		posted := parseTime(j.FirstPub)
		if posted == nil {
			posted = parseTime(j.UpdatedAt)
		}
		jobs = append(jobs, Job{
			ExternalID: strconv.FormatInt(j.ID, 10), Title: j.Title, Location: j.Location.Name,
			Description: StripHTML(html.UnescapeString(j.Content)), URL: j.AbsoluteURL, PostedAt: posted,
		})
	}
	return jobs, nil
}

func (f *Fetcher) lever(ctx context.Context, base, site string) ([]Job, error) {
	var payload []struct {
		ID               string `json:"id"`
		Text             string `json:"text"`
		HostedURL        string `json:"hostedUrl"`
		CreatedAt        int64  `json:"createdAt"`
		DescriptionPlain string `json:"descriptionPlain"`
		AdditionalPlain  string `json:"additionalPlain"`
		Lists            []struct {
			Text    string `json:"text"`
			Content string `json:"content"`
		} `json:"lists"`
		Categories struct {
			Location   string `json:"location"`
			Commitment string `json:"commitment"`
		} `json:"categories"`
		WorkplaceType string `json:"workplaceType"`
	}
	if err := f.getJSON(ctx, base+"/v0/postings/"+url.PathEscape(site)+"?mode=json", &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload))
	for _, j := range payload {
		desc := j.DescriptionPlain
		for _, l := range j.Lists {
			desc += "\n\n" + l.Text + "\n" + StripHTML(l.Content)
		}
		desc += "\n\n" + j.AdditionalPlain
		var posted *time.Time
		if j.CreatedAt > 0 {
			t := time.UnixMilli(j.CreatedAt).UTC()
			posted = &t
		}
		loc := j.Categories.Location
		if j.WorkplaceType == "remote" && !strings.Contains(strings.ToLower(loc), "remote") {
			loc = strings.TrimSpace(loc + " (Remote)")
		}
		jobs = append(jobs, Job{
			ExternalID: j.ID, Title: j.Text, Location: loc, EmploymentType: j.Categories.Commitment,
			Description: strings.TrimSpace(desc), URL: j.HostedURL, PostedAt: posted,
		})
	}
	return jobs, nil
}

func (f *Fetcher) ashby(ctx context.Context, org string) ([]Job, error) {
	var payload struct {
		Jobs []struct {
			ID               string `json:"id"`
			Title            string `json:"title"`
			Location         string `json:"location"`
			EmploymentType   string `json:"employmentType"`
			JobURL           string `json:"jobUrl"`
			PublishedAt      string `json:"publishedAt"`
			DescriptionPlain string `json:"descriptionPlain"`
			IsRemote         bool   `json:"isRemote"`
			IsListed         *bool  `json:"isListed"`
		} `json:"jobs"`
	}
	if err := f.getJSON(ctx, "https://api.ashbyhq.com/posting-api/job-board/"+url.PathEscape(org), &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		if j.IsListed != nil && !*j.IsListed {
			continue
		}
		loc := j.Location
		if j.IsRemote && !strings.Contains(strings.ToLower(loc), "remote") {
			loc = strings.TrimSpace(loc + " (Remote)")
		}
		jobs = append(jobs, Job{
			ExternalID: j.ID, Title: j.Title, Location: loc, EmploymentType: j.EmploymentType,
			Description: j.DescriptionPlain, URL: j.JobURL, PostedAt: parseTime(j.PublishedAt),
		})
	}
	return jobs, nil
}

func (f *Fetcher) smartrecruiters(ctx context.Context, company string) ([]Job, error) {
	var payload struct {
		Content []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			ReleasedDate string `json:"releasedDate"`
			Location     struct {
				City    string `json:"city"`
				Country string `json:"country"`
				Remote  bool   `json:"remote"`
			} `json:"location"`
			TypeOfEmployment struct {
				Label string `json:"label"`
			} `json:"typeOfEmployment"`
		} `json:"content"`
	}
	if err := f.getJSON(ctx, "https://api.smartrecruiters.com/v1/companies/"+url.PathEscape(company)+"/postings?limit=100", &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload.Content))
	for _, j := range payload.Content {
		loc := strings.Trim(strings.Join([]string{j.Location.City, strings.ToUpper(j.Location.Country)}, ", "), ", ")
		if j.Location.Remote {
			loc = strings.TrimSpace(loc + " (Remote)")
		}
		jobs = append(jobs, Job{
			ExternalID: j.ID, Title: j.Name, Location: loc, EmploymentType: j.TypeOfEmployment.Label,
			URL: "https://jobs.smartrecruiters.com/" + url.PathEscape(company) + "/" + j.ID, PostedAt: parseTime(j.ReleasedDate),
		})
	}
	return jobs, nil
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
