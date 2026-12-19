package connectors

import (
	"context"
	"errors"
	"html"
	"net/url"
	"strconv"
	"strings"
)

// greenhouse fetches all public listings from one configured Greenhouse board.
func (f *Fetcher) greenhouse(ctx context.Context, token string) ([]Job, error) {
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "/?#") {
		return nil, errors.New("invalid Greenhouse board token")
	}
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
	endpoint := "https://boards-api.greenhouse.io/v1/boards/" + url.PathEscape(token) + "/jobs?content=true"
	if err := f.getJSON(ctx, endpoint, &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		posted := parseTime(j.UpdatedAt)
		if posted == nil {
			posted = parseTime(j.FirstPub)
		}
		jobs = append(jobs, Job{
			ExternalID: strconv.FormatInt(j.ID, 10), Title: j.Title, Location: j.Location.Name,
			Description: StripHTML(html.UnescapeString(j.Content)), URL: j.AbsoluteURL, PostedAt: posted,
		})
	}
	return jobs, nil
}
