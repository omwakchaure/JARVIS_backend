package connectors

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// workable reads apply.workable.com/<account> through Workable's public widget API.
func (f *Fetcher) workable(ctx context.Context, account string) ([]Job, error) {
	var payload struct {
		Jobs []struct {
			Title          string `json:"title"`
			Shortcode      string `json:"shortcode"`
			EmploymentType string `json:"employment_type"`
			Telecommuting  bool   `json:"telecommuting"`
			URL            string `json:"url"`
			PublishedOn    string `json:"published_on"`
			City           string `json:"city"`
			State          string `json:"state"`
			Country        string `json:"country"`
			Description    string `json:"description"`
		} `json:"jobs"`
	}
	if err := f.getJSON(ctx, "https://apply.workable.com/api/v1/widget/accounts/"+url.PathEscape(account)+"?details=true", &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		loc := joinNonEmpty(", ", j.City, j.Country)
		if j.Telecommuting {
			loc = strings.TrimSpace(loc + " (Remote)")
		}
		jobs = append(jobs, Job{
			ExternalID: j.Shortcode, Title: j.Title, Location: loc, EmploymentType: j.EmploymentType,
			Description: StripHTML(j.Description), URL: j.URL, PostedAt: parseTime(j.PublishedOn),
		})
	}
	return jobs, nil
}

// recruitee reads <company>.recruitee.com/api/offers.
func (f *Fetcher) recruitee(ctx context.Context, company string) ([]Job, error) {
	var payload struct {
		Offers []struct {
			ID             int64  `json:"id"`
			Title          string `json:"title"`
			City           string `json:"city"`
			Country        string `json:"country"`
			Remote         bool   `json:"remote"`
			CareersURL     string `json:"careers_url"`
			Description    string `json:"description"`
			Requirements   string `json:"requirements"`
			PublishedAt    string `json:"published_at"`
			EmploymentType string `json:"employment_type_code"`
		} `json:"offers"`
	}
	if err := f.getJSON(ctx, "https://"+url.PathEscape(company)+".recruitee.com/api/offers/", &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload.Offers))
	for _, j := range payload.Offers {
		loc := joinNonEmpty(", ", j.City, j.Country)
		if j.Remote {
			loc = strings.TrimSpace(loc + " (Remote)")
		}
		desc := StripHTML(j.Description)
		if r := StripHTML(j.Requirements); r != "" {
			desc += "\n\n" + r
		}
		jobs = append(jobs, Job{
			ExternalID: strconv.FormatInt(j.ID, 10), Title: j.Title, Location: loc,
			EmploymentType: strings.ReplaceAll(j.EmploymentType, "_", " "), Description: desc,
			URL: j.CareersURL, PostedAt: parseTime(j.PublishedAt),
		})
	}
	return jobs, nil
}

// breezy reads <company>.breezy.hr/json (titles and locations only — no descriptions).
func (f *Fetcher) breezy(ctx context.Context, company string) ([]Job, error) {
	var payload []struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		URL           string `json:"url"`
		PublishedDate string `json:"published_date"`
		Type          struct {
			Name string `json:"name"`
		} `json:"type"`
		Location struct {
			Name     string `json:"name"`
			IsRemote bool   `json:"is_remote"`
		} `json:"location"`
	}
	if err := f.getJSON(ctx, "https://"+url.PathEscape(company)+".breezy.hr/json", &payload); err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(payload))
	for _, j := range payload {
		loc := j.Location.Name
		if j.Location.IsRemote && !strings.Contains(strings.ToLower(loc), "remote") {
			loc = strings.TrimSpace(loc + " (Remote)")
		}
		jobs = append(jobs, Job{
			ExternalID: j.ID, Title: j.Name, Location: loc, EmploymentType: j.Type.Name,
			URL: j.URL, PostedAt: parseTime(j.PublishedDate),
		})
	}
	return jobs, nil
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}
