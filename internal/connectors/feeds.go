package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"jarvis/backend/internal/jobfit"
)

// Keys holds optional API keys for the keyed (free-tier) job feeds.
type Keys struct {
	Country       string // two-letter country code used by Adzuna and JSearch (default "in")
	AdzunaAppID   string
	AdzunaAppKey  string
	JoobleKey     string
	JSearchAPIKey string // OpenWeb Ninja JSearch API key
	RapidAPIKey   string // legacy RapidAPI key
	FindworkKey   string
}

// Query is a keyword job search across feeds.
type Query struct {
	Keywords        string `json:"keywords"`
	Location        string `json:"location"`
	RemoteOnly      bool   `json:"remote_only"`
	DatePosted      string `json:"date_posted"`
	JobRequirements string `json:"job_requirements"`
	NumPages        int    `json:"num_pages"`
}

// Posting is a job from a keyword feed (it carries its own company name).
type Posting struct {
	Job
	Company string
	Via     string // original publisher, e.g. "LinkedIn" for a JSearch result
	Salary  string
	Remote  bool
	Tags    []string
}

// FeedInfo describes a feed for the UI.
type FeedInfo struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Site      string   `json:"site"`
	Coverage  string   `json:"coverage"`
	NeedsKey  bool     `json:"needs_key"`
	Enabled   bool     `json:"enabled"`
	KeyEnv    []string `json:"key_env,omitempty"`
	SignupURL string   `json:"signup_url,omitempty"`
	Free      string   `json:"free"`
}

type feed struct {
	info     FeedInfo
	enabled  func(Keys) bool
	search   func(*Fetcher, context.Context, Query) ([]Posting, error)
	filtered bool // the API already filters by keywords and location server-side
}

const maxPerFeed = 200

var ErrFeedDisabled = errors.New("this source needs an API key — add it to backend/.env")

var feeds = []feed{
	{info: FeedInfo{ID: "remotive", Label: "Remotive", Site: "https://remotive.com", Coverage: "Remote tech jobs worldwide", Free: "Free · no key"},
		search: (*Fetcher).remotive},
	{info: FeedInfo{ID: "himalayas", Label: "Himalayas", Site: "https://himalayas.app", Coverage: "Remote jobs, salaries, many in India/APAC", Free: "Free · no key"},
		search: (*Fetcher).himalayas},
	{info: FeedInfo{ID: "jobicy", Label: "Jobicy", Site: "https://jobicy.com", Coverage: "Remote jobs worldwide", Free: "Free · no key"},
		search: (*Fetcher).jobicy},
	{info: FeedInfo{ID: "remoteok", Label: "Remote OK", Site: "https://remoteok.com", Coverage: "Latest remote jobs (≈100 newest)", Free: "Free · no key"},
		search: (*Fetcher).remoteok},
	{info: FeedInfo{ID: "arbeitnow", Label: "Arbeitnow", Site: "https://www.arbeitnow.com", Coverage: "Europe (mostly Germany), visa-sponsored roles", Free: "Free · no key"},
		search: (*Fetcher).arbeitnow},
	{info: FeedInfo{ID: "jsearch", Label: "JSearch (LinkedIn · Naukri · Indeed)", Site: "https://www.openwebninja.com/api/jsearch",
		Coverage: "Google for Jobs — LinkedIn, Naukri, Indeed, Glassdoor, company sites", Free: "OpenWeb Ninja plan",
		NeedsKey: true, KeyEnv: []string{"JSEARCH_API_KEY"}, SignupURL: "https://app.openwebninja.com/api/jsearch/overview"},
		enabled: func(k Keys) bool { return k.JSearchAPIKey != "" }, search: (*Fetcher).jsearch, filtered: true},
	{info: FeedInfo{ID: "adzuna", Label: "Adzuna", Site: "https://www.adzuna.in", Coverage: "Aggregator for India, UK, US, EU and more", Free: "Free key",
		NeedsKey: true, KeyEnv: []string{"ADZUNA_APP_ID", "ADZUNA_APP_KEY"}, SignupURL: "https://developer.adzuna.com/signup"},
		enabled: func(k Keys) bool { return k.AdzunaAppID != "" && k.AdzunaAppKey != "" }, search: (*Fetcher).adzuna, filtered: true},
	{info: FeedInfo{ID: "jooble", Label: "Jooble", Site: "https://jooble.org", Coverage: "Aggregator, 60+ countries incl. India (shows the original site)", Free: "Free key",
		NeedsKey: true, KeyEnv: []string{"JOOBLE_API_KEY"}, SignupURL: "https://jooble.org/api/about"},
		enabled: func(k Keys) bool { return k.JoobleKey != "" }, search: (*Fetcher).jooble, filtered: true},
	{info: FeedInfo{ID: "findwork", Label: "Findwork", Site: "https://findwork.dev", Coverage: "Developer jobs (HN, remote boards…)", Free: "Free key",
		NeedsKey: true, KeyEnv: []string{"FINDWORK_API_KEY"}, SignupURL: "https://findwork.dev/developers/"},
		enabled: func(k Keys) bool { return k.FindworkKey != "" }, search: (*Fetcher).findwork, filtered: true},
}

// Feeds lists every keyword feed and whether it can run with the configured keys.
func (f *Fetcher) Feeds() []FeedInfo {
	out := make([]FeedInfo, 0, len(feeds))
	for _, fd := range feeds {
		info := fd.info
		info.Enabled = fd.enabled == nil || fd.enabled(f.Keys)
		out = append(out, info)
	}
	return out
}

// FeedLabel returns the display name of a feed ID.
func FeedLabel(id string) string {
	for _, fd := range feeds {
		if fd.info.ID == id {
			return fd.info.Label
		}
	}
	return id
}

// SearchFeed runs one feed and keeps only postings relevant to the query.
func (f *Fetcher) SearchFeed(ctx context.Context, id string, q Query) ([]Posting, error) {
	for _, fd := range feeds {
		if fd.info.ID != id {
			continue
		}
		if fd.enabled != nil && !fd.enabled(f.Keys) {
			return nil, ErrFeedDisabled
		}
		raw, err := fd.search(f, ctx, q)
		if err != nil {
			return nil, err
		}
		m := newMatcher(q, fd.filtered)
		out := make([]Posting, 0, len(raw))
		seen := map[string]bool{}
		for _, p := range raw {
			if p.ExternalID == "" || p.Title == "" || seen[p.ExternalID] || !m.keep(p) {
				continue
			}
			seen[p.ExternalID] = true
			if p.Via == "" {
				p.Via = fd.info.Label
			}
			p.Location = shortLocation(p.Location)
			out = append(out, p)
			if len(out) >= maxPerFeed {
				break
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown source %q", id)
}

// ---------------------------------------------------------------- relevance

// Generic role words don't narrow a search: "react developer" should match "React Engineer".
var genericWords = map[string]bool{
	"developer": true, "developers": true, "engineer": true, "engineers": true, "engineering": true, "dev": true,
	"job": true, "jobs": true, "role": true, "roles": true, "remote": true, "senior": true, "sr": true, "junior": true,
	"jr": true, "lead": true, "staff": true, "principal": true, "intern": true, "internship": true, "fresher": true,
	"and": true, "or": true, "the": true, "in": true, "of": true, "for": true, "a": true, "with": true,
}

var (
	anywhereRe = regexp.MustCompile(`(?i)\b(anywhere|worldwide|global)\b`)
	remoteRe   = regexp.MustCompile(`(?i)\b(remote|anywhere|worldwide|work from home|wfh)\b`)
)

// openToAnyone reports whether a remote job's location has no country restriction.
func openToAnyone(loc string) bool {
	l := strings.ToLower(strings.TrimSpace(loc))
	return l == "" || l == "remote" || anywhereRe.MatchString(l)
}

// coreKeywords drops generic role words so APIs that do phrase search ("react developer")
// get the meaningful part ("react").
func coreKeywords(kw string) string {
	var core []string
	for _, tok := range strings.Fields(kw) {
		if !genericWords[strings.ToLower(strings.Trim(tok, ",;:()\"'"))] {
			core = append(core, tok)
		}
	}
	if len(core) == 0 {
		return strings.TrimSpace(kw)
	}
	return strings.Join(core, " ")
}

// shortLocation turns a 30-country list into "Australia, Austria, Belgium +27 more (Remote)".
func shortLocation(loc string) string {
	suffix := ""
	if strings.HasSuffix(loc, " (Remote)") {
		loc, suffix = strings.TrimSuffix(loc, " (Remote)"), " (Remote)"
	}
	parts := strings.Split(loc, ",")
	if len(parts) <= 4 {
		return loc + suffix
	}
	for i, p := range parts { // never hide India behind "+27 more"
		if i > 0 && jobfit.IsIndia(p) {
			parts[0], parts[i] = parts[i], parts[0]
			break
		}
	}
	return fmt.Sprintf("%s +%d more%s", strings.TrimSpace(strings.Join(parts[:3], ",")), len(parts)-3, suffix)
}

type matcher struct {
	core, generic []*regexp.Regexp
	phrase        *regexp.Regexp // the core words next to each other: "full stack", "full-stack"
	location      string
	remoteOnly    bool
	skipText      bool
}

func wordRe(tok string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^a-z0-9+#])` + regexp.QuoteMeta(tok) + `(?:$|[^a-z0-9+#])`)
}

func newMatcher(q Query, serverFiltered bool) matcher {
	m := matcher{location: strings.ToLower(strings.TrimSpace(q.Location)), remoteOnly: q.RemoteOnly, skipText: serverFiltered}
	for _, tok := range strings.Fields(strings.ToLower(q.Keywords)) {
		tok = strings.Trim(tok, ",;:()\"'")
		if tok == "" {
			continue
		}
		if genericWords[tok] {
			m.generic = append(m.generic, wordRe(tok))
		} else {
			m.core = append(m.core, wordRe(tok))
		}
	}
	if core := strings.Fields(strings.ToLower(coreKeywords(q.Keywords))); len(m.core) > 0 {
		for i := range core {
			core[i] = regexp.QuoteMeta(strings.Trim(core[i], ",;:()\"'"))
		}
		m.phrase = regexp.MustCompile(`(?:^|[^a-z0-9+#])` + strings.Join(core, `[\s\-/.]*`) + `(?:$|[^a-z0-9+#])`)
	}
	if serverFiltered {
		m.location = ""
	}
	return m
}

func (m matcher) keep(p Posting) bool {
	if m.remoteOnly && !p.Remote && !remoteRe.MatchString(p.Location) {
		return false
	}
	if jobfit.IsIndia(m.location) {
		// India searches return Indian jobs only, not "worldwide" remote ones. A remote job open to
		// all of India suits a search for Pune; an on-site job in another city does not.
		if jobfit.ClassifyLocation(p.Location, p.Salary) != jobfit.ReachIndia {
			return false
		}
		if m.location != "india" && !p.Remote && !strings.Contains(strings.ToLower(p.Location), m.location) {
			return false
		}
	} else if m.location != "" && !strings.Contains(strings.ToLower(p.Location), m.location) {
		base := strings.TrimSuffix(p.Location, " (Remote)")
		if !p.Remote || !openToAnyone(base) {
			return false
		}
	}
	if m.skipText {
		return true
	}
	title := strings.ToLower(p.Title)
	if len(m.core) > 0 {
		inTitle := true
		for _, re := range m.core {
			inTitle = inTitle && re.MatchString(title)
		}
		if inTitle {
			return true
		}
		// Otherwise it must be a software role that mentions the exact phrase. Without this, a Senior Accountant
		// ("full-time", "our tech stack") passes a "full stack" search.
		if jobfit.ClassifyTitle(p.Title) == jobfit.RoleOther {
			return false
		}
		return m.phrase.MatchString(strings.ToLower(strings.Join(p.Tags, " , ") + " , " + p.Description))
	}
	if len(m.generic) == 0 {
		return true
	}
	for _, re := range m.generic {
		if re.MatchString(title) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- helpers

func salaryRange(min, max float64, currency, period string) string {
	if min <= 0 && max <= 0 {
		return ""
	}
	short := func(v float64) string {
		switch {
		case v >= 1_000_000:
			return strconv.FormatFloat(math.Round(v/100_000)/10, 'f', -1, 64) + "M"
		case v >= 1_000:
			return strconv.FormatFloat(math.Round(v/100)/10, 'f', -1, 64) + "k"
		}
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	s := short(min)
	if max > 0 && max != min {
		if min > 0 {
			s += " – " + short(max)
		} else {
			s = "up to " + short(max)
		}
	}
	if currency != "" {
		s = strings.ToUpper(currency) + " " + s
	}
	if period != "" {
		s += " / " + strings.ToLower(strings.TrimSuffix(strings.ToLower(period), "ly"))
	}
	return s
}

func unixTime(sec int64) *time.Time {
	if sec <= 0 {
		return nil
	}
	if sec > 1e12 { // milliseconds
		sec /= 1000
	}
	t := time.Unix(sec, 0).UTC()
	return &t
}

func remoteLocation(loc string) string {
	loc = strings.TrimSpace(loc)
	if loc == "" {
		return "Remote"
	}
	if strings.Contains(strings.ToLower(loc), "remote") {
		return loc
	}
	return loc + " (Remote)"
}

// ---------------------------------------------------------------- key-free feeds

func (f *Fetcher) remotive(ctx context.Context, q Query) ([]Posting, error) {
	var payload struct {
		Jobs []struct {
			ID          int64    `json:"id"`
			URL         string   `json:"url"`
			Title       string   `json:"title"`
			CompanyName string   `json:"company_name"`
			Tags        []string `json:"tags"`
			JobType     string   `json:"job_type"`
			Published   string   `json:"publication_date"`
			Location    string   `json:"candidate_required_location"`
			Salary      string   `json:"salary"`
			Description string   `json:"description"`
		} `json:"jobs"`
	}
	v := url.Values{"limit": {"150"}}
	if kw := coreKeywords(q.Keywords); kw != "" {
		v.Set("search", kw)
	}
	if err := f.getJSON(ctx, "https://remotive.com/api/remote-jobs?"+v.Encode(), &payload); err != nil {
		return nil, err
	}
	out := make([]Posting, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		out = append(out, Posting{
			Job: Job{ExternalID: strconv.FormatInt(j.ID, 10), Title: j.Title, Location: remoteLocation(j.Location),
				EmploymentType: strings.ReplaceAll(j.JobType, "_", " "), Description: StripHTML(j.Description), URL: j.URL, PostedAt: parseTime(j.Published)},
			Company: j.CompanyName, Salary: j.Salary, Remote: true, Tags: j.Tags,
		})
	}
	return out, nil
}

func (f *Fetcher) himalayas(ctx context.Context, q Query) ([]Posting, error) {
	type hjob struct {
		Title        string   `json:"title"`
		CompanyName  string   `json:"companyName"`
		Employment   string   `json:"employmentType"`
		MinSalary    *float64 `json:"minSalary"`
		MaxSalary    *float64 `json:"maxSalary"`
		Currency     *string  `json:"currency"`
		Locations    []string `json:"locationRestrictions"`
		Categories   []string `json:"categories"`
		Description  string   `json:"description"`
		PubDate      int64    `json:"pubDate"`
		Application  string   `json:"applicationLink"`
		GUID         string   `json:"guid"`
		SalaryPeriod string   `json:"salaryPeriod"`
	}
	var all []hjob
	kw := strings.TrimSpace(q.Keywords)
	fetch := func(pages int, extra url.Values) error {
		for page := 1; page <= pages; page++ {
			var payload struct {
				Jobs []hjob `json:"jobs"`
			}
			endpoint := "https://himalayas.app/jobs/api?limit=20"
			if kw != "" {
				v := url.Values{"q": {kw}, "page": {strconv.Itoa(page)}}
				for k := range extra {
					v.Set(k, extra.Get(k))
				}
				endpoint = "https://himalayas.app/jobs/api/search?" + v.Encode()
			}
			if err := f.getJSON(ctx, endpoint, &payload); err != nil {
				if len(all) > 0 {
					return nil // keep what we already have
				}
				return err
			}
			all = append(all, payload.Jobs...)
			if len(payload.Jobs) < 20 || kw == "" {
				return nil
			}
		}
		return nil
	}
	filter := url.Values{}
	if jobfit.IsIndia(q.Location) {
		filter.Set("country", "India")
		// Entry-level roles are easily buried under senior ones, so ask for them separately.
		if err := fetch(2, url.Values{"country": {"India"}, "seniority": {"Entry-level"}}); err != nil {
			return nil, err
		}
	}
	if err := fetch(3, filter); err != nil {
		return nil, err
	}
	out := make([]Posting, 0, len(all))
	for _, j := range all {
		loc := strings.Join(j.Locations, ", ")
		if loc == "" {
			loc = "Worldwide"
		}
		var min, max float64
		cur := ""
		if j.MinSalary != nil {
			min = *j.MinSalary
		}
		if j.MaxSalary != nil {
			max = *j.MaxSalary
		}
		if j.Currency != nil {
			cur = *j.Currency
		}
		id := j.GUID
		if id == "" {
			id = j.Application
		}
		link := j.GUID
		if link == "" {
			link = j.Application
		}
		tags := make([]string, 0, len(j.Categories))
		for _, c := range j.Categories {
			tags = append(tags, strings.ReplaceAll(c, "-", " "))
		}
		out = append(out, Posting{
			Job: Job{ExternalID: id, Title: j.Title, Location: remoteLocation(loc), EmploymentType: j.Employment,
				Description: StripHTML(j.Description), URL: link, PostedAt: unixTime(j.PubDate)},
			Company: j.CompanyName, Salary: salaryRange(min, max, cur, j.SalaryPeriod), Remote: true, Tags: tags,
		})
	}
	return out, nil
}

func (f *Fetcher) jobicy(ctx context.Context, q Query) ([]Posting, error) {
	var payload struct {
		Jobs []struct {
			ID          int64    `json:"id"`
			URL         string   `json:"url"`
			Title       string   `json:"jobTitle"`
			Company     string   `json:"companyName"`
			Industry    []string `json:"jobIndustry"`
			JobType     []string `json:"jobType"`
			Geo         string   `json:"jobGeo"`
			Level       string   `json:"jobLevel"`
			Description string   `json:"jobDescription"`
			PubDate     string   `json:"pubDate"`
			SalaryMin   float64  `json:"salaryMin"`
			SalaryMax   float64  `json:"salaryMax"`
			SalaryCur   string   `json:"salaryCurrency"`
			SalaryPer   string   `json:"salaryPeriod"`
		} `json:"jobs"`
	}
	v := url.Values{"count": {"100"}}
	if kw := coreKeywords(q.Keywords); kw != "" {
		v.Set("tag", kw)
	}
	if err := f.getJSON(ctx, "https://jobicy.com/api/v2/remote-jobs?"+v.Encode(), &payload); err != nil {
		return nil, err
	}
	out := make([]Posting, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		out = append(out, Posting{
			Job: Job{ExternalID: strconv.FormatInt(j.ID, 10), Title: html2text(j.Title), Location: remoteLocation(j.Geo),
				EmploymentType: strings.Join(j.JobType, ", "), Description: StripHTML(j.Description), URL: j.URL, PostedAt: parseTime(j.PubDate)},
			Company: html2text(j.Company), Salary: salaryRange(j.SalaryMin, j.SalaryMax, j.SalaryCur, j.SalaryPer), Remote: true,
			Tags: append(append([]string{}, j.Industry...), j.Level),
		})
	}
	return out, nil
}

func (f *Fetcher) remoteok(ctx context.Context, q Query) ([]Posting, error) {
	var payload []struct {
		ID          string   `json:"id"`
		Epoch       int64    `json:"epoch"`
		Company     string   `json:"company"`
		Position    string   `json:"position"`
		Tags        []string `json:"tags"`
		Description string   `json:"description"`
		Location    string   `json:"location"`
		URL         string   `json:"url"`
		SalaryMin   float64  `json:"salary_min"`
		SalaryMax   float64  `json:"salary_max"`
	}
	endpoint := "https://remoteok.com/api"
	if toks := strings.Fields(strings.ToLower(q.Keywords)); len(toks) == 1 && !genericWords[toks[0]] {
		endpoint += "?tag=" + url.QueryEscape(toks[0])
	}
	if err := f.getJSON(ctx, endpoint, &payload); err != nil {
		return nil, err
	}
	out := make([]Posting, 0, len(payload))
	for _, j := range payload {
		if j.ID == "" { // first element is the legal notice
			continue
		}
		out = append(out, Posting{
			Job: Job{ExternalID: j.ID, Title: fixMojibake(html2text(j.Position)), Location: remoteLocation(fixMojibake(j.Location)),
				Description: fixMojibake(StripHTML(j.Description)), URL: j.URL, PostedAt: unixTime(j.Epoch)},
			// Remote OK tags are often keyword-stuffed, so they're not used for matching.
			Company: fixMojibake(html2text(j.Company)), Salary: salaryRange(j.SalaryMin, j.SalaryMax, "USD", "year"), Remote: true,
		})
	}
	return out, nil
}

func (f *Fetcher) arbeitnow(ctx context.Context, q Query) ([]Posting, error) {
	if jobfit.IsIndia(q.Location) {
		return nil, nil // German job board: nothing to find
	}
	var out []Posting
	for page := 1; page <= 3; page++ {
		var payload struct {
			Data []struct {
				Slug        string   `json:"slug"`
				Company     string   `json:"company_name"`
				Title       string   `json:"title"`
				Description string   `json:"description"`
				Remote      bool     `json:"remote"`
				URL         string   `json:"url"`
				Tags        []string `json:"tags"`
				JobTypes    []string `json:"job_types"`
				Location    string   `json:"location"`
				CreatedAt   int64    `json:"created_at"`
			} `json:"data"`
		}
		if err := f.getJSON(ctx, "https://www.arbeitnow.com/api/job-board-api?page="+strconv.Itoa(page), &payload); err != nil {
			if page > 1 {
				break
			}
			return nil, err
		}
		for _, j := range payload.Data {
			loc := j.Location
			if j.Remote {
				loc = remoteLocation(loc)
			}
			out = append(out, Posting{
				Job: Job{ExternalID: j.Slug, Title: j.Title, Location: loc, EmploymentType: strings.Join(j.JobTypes, ", "),
					Description: StripHTML(j.Description), URL: j.URL, PostedAt: unixTime(j.CreatedAt)},
				Company: j.Company, Remote: j.Remote, Tags: j.Tags,
			})
		}
		if len(payload.Data) == 0 {
			break
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- keyed feeds

func (k Keys) country() string {
	if c := strings.ToLower(strings.TrimSpace(k.Country)); len(c) == 2 {
		return c
	}
	return "in"
}

func (f *Fetcher) adzuna(ctx context.Context, q Query) ([]Posting, error) {
	type ajob struct {
		ID          string  `json:"id"`
		Title       string  `json:"title"`
		Description string  `json:"description"`
		RedirectURL string  `json:"redirect_url"`
		Created     string  `json:"created"`
		Contract    string  `json:"contract_time"`
		SalaryMin   float64 `json:"salary_min"`
		SalaryMax   float64 `json:"salary_max"`
		Company     struct {
			DisplayName string `json:"display_name"`
		} `json:"company"`
		Location struct {
			DisplayName string `json:"display_name"`
		} `json:"location"`
	}
	var out []Posting
	cc := f.Keys.country()
	for page := 1; page <= 2; page++ {
		v := url.Values{"app_id": {f.Keys.AdzunaAppID}, "app_key": {f.Keys.AdzunaAppKey}, "results_per_page": {"50"},
			"content-type": {"application/json"}, "sort_by": {"date"}}
		what := strings.TrimSpace(q.Keywords)
		if q.RemoteOnly {
			what = strings.TrimSpace(what + " remote")
		}
		if what != "" {
			v.Set("what", what)
		}
		if loc := strings.TrimSpace(q.Location); loc != "" {
			v.Set("where", loc)
		}
		var payload struct {
			Results []ajob `json:"results"`
		}
		if err := f.getJSON(ctx, fmt.Sprintf("https://api.adzuna.com/v1/api/jobs/%s/search/%d?%s", cc, page, v.Encode()), &payload); err != nil {
			if page > 1 {
				break
			}
			return nil, err
		}
		for _, j := range payload.Results {
			loc := j.Location.DisplayName
			remote := strings.Contains(strings.ToLower(j.Title+" "+loc), "remote")
			out = append(out, Posting{
				Job: Job{ExternalID: j.ID, Title: html2text(j.Title), Location: loc, EmploymentType: strings.ReplaceAll(j.Contract, "_", " "),
					Description: html2text(j.Description), URL: j.RedirectURL, PostedAt: parseTime(j.Created)},
				Company: j.Company.DisplayName, Salary: salaryRange(j.SalaryMin, j.SalaryMax, adzunaCurrency(cc), "year"), Remote: remote,
			})
		}
		if len(payload.Results) < 50 {
			break
		}
	}
	return out, nil
}

func adzunaCurrency(cc string) string {
	switch cc {
	case "in":
		return "INR"
	case "gb":
		return "GBP"
	case "us":
		return "USD"
	case "ca":
		return "CAD"
	case "au":
		return "AUD"
	case "de", "fr", "nl", "it", "es", "at", "be":
		return "EUR"
	}
	return ""
}

func (f *Fetcher) jooble(ctx context.Context, q Query) ([]Posting, error) {
	var payload struct {
		Jobs []struct {
			ID       json.Number `json:"id"`
			Title    string      `json:"title"`
			Location string      `json:"location"`
			Snippet  string      `json:"snippet"`
			Salary   string      `json:"salary"`
			Source   string      `json:"source"`
			Type     string      `json:"type"`
			Link     string      `json:"link"`
			Company  string      `json:"company"`
			Updated  string      `json:"updated"`
		} `json:"jobs"`
	}
	kw := strings.TrimSpace(q.Keywords)
	if q.RemoteOnly {
		kw = strings.TrimSpace(kw + " remote")
	}
	body := map[string]string{"keywords": kw, "location": strings.TrimSpace(q.Location), "page": "1", "ResultOnPage": "100"}
	if err := f.doJSON(ctx, http.MethodPost, "https://jooble.org/api/"+url.PathEscape(f.Keys.JoobleKey), body, nil, &payload); err != nil {
		return nil, err
	}
	out := make([]Posting, 0, len(payload.Jobs))
	for _, j := range payload.Jobs {
		out = append(out, Posting{
			Job: Job{ExternalID: j.ID.String(), Title: html2text(j.Title), Location: j.Location, EmploymentType: j.Type,
				Description: html2text(j.Snippet), URL: j.Link, PostedAt: parseTime(j.Updated)},
			Company: j.Company, Via: publisherName(j.Source), Salary: j.Salary,
			Remote: strings.Contains(strings.ToLower(j.Location+" "+j.Title), "remote"),
		})
	}
	return out, nil
}

func (f *Fetcher) jsearch(ctx context.Context, q Query) ([]Posting, error) {
	var payload struct {
		Status string `json:"status"`
		Data   struct {
			Jobs []struct {
				ID          string   `json:"job_id"`
				Title       string   `json:"job_title"`
				Employer    string   `json:"employer_name"`
				Publisher   string   `json:"job_publisher"`
				Employment  string   `json:"job_employment_type"`
				ApplyLink   string   `json:"job_apply_link"`
				Description string   `json:"job_description"`
				IsRemote    bool     `json:"job_is_remote"`
				PostedAt    string   `json:"job_posted_at_datetime_utc"`
				PostedTS    int64    `json:"job_posted_at_timestamp"`
				Location    string   `json:"job_location"`
				City        string   `json:"job_city"`
				State       string   `json:"job_state"`
				Country     string   `json:"job_country"`
				MinSalary   *float64 `json:"job_min_salary"`
				MaxSalary   *float64 `json:"job_max_salary"`
				SalaryCur   string   `json:"job_salary_currency"`
				SalaryPer   string   `json:"job_salary_period"`
			} `json:"jobs"`
		} `json:"data"`
	}
	query := strings.TrimSpace(q.Keywords)
	if loc := strings.TrimSpace(q.Location); loc != "" {
		query += " in " + loc
	}
	pages := q.NumPages
	if pages < 1 {
		pages = 1
	}
	if pages > 20 {
		pages = 20
	}
	datePosted := q.DatePosted
	if datePosted == "" {
		datePosted = "all"
	}
	v := url.Values{"query": {query}, "num_pages": {strconv.Itoa(pages)}, "date_posted": {datePosted}, "country": {f.Keys.country()}}
	if q.JobRequirements != "" {
		v.Set("job_requirements", q.JobRequirements)
	}
	if q.RemoteOnly {
		v.Set("work_from_home", "true")
	}
	headers := map[string]string{"x-api-key": f.Keys.JSearchAPIKey}
	if err := f.doJSON(ctx, http.MethodGet, "https://api.openwebninja.com/jsearch/search-v2?"+v.Encode(), nil, headers, &payload); err != nil {
		return nil, err
	}
	out := make([]Posting, 0, len(payload.Data.Jobs))
	for _, j := range payload.Data.Jobs {
		loc := j.Location
		if loc == "" {
			loc = joinNonEmpty(", ", j.City, j.State, j.Country)
		}
		if j.IsRemote {
			loc = remoteLocation(loc)
		}
		posted := parseTime(j.PostedAt)
		if posted == nil {
			posted = unixTime(j.PostedTS)
		}
		var min, max float64
		if j.MinSalary != nil {
			min = *j.MinSalary
		}
		if j.MaxSalary != nil {
			max = *j.MaxSalary
		}
		out = append(out, Posting{
			Job: Job{ExternalID: j.ID, Title: j.Title, Location: loc, EmploymentType: strings.ReplaceAll(strings.ToLower(j.Employment), "fulltime", "full-time"),
				Description: j.Description, URL: j.ApplyLink, PostedAt: posted},
			Company: j.Employer, Via: j.Publisher, Salary: salaryRange(min, max, j.SalaryCur, j.SalaryPer), Remote: j.IsRemote,
		})
	}
	return out, nil
}

func (f *Fetcher) findwork(ctx context.Context, q Query) ([]Posting, error) {
	var payload struct {
		Results []struct {
			ID         int64    `json:"id"`
			Role       string   `json:"role"`
			Company    string   `json:"company_name"`
			Location   string   `json:"location"`
			Remote     bool     `json:"remote"`
			URL        string   `json:"url"`
			Text       string   `json:"text"`
			DatePosted string   `json:"date_posted"`
			Employment string   `json:"employment_type"`
			Keywords   []string `json:"keywords"`
		} `json:"results"`
	}
	v := url.Values{"sort_by": {"date"}}
	if kw := strings.TrimSpace(q.Keywords); kw != "" {
		v.Set("search", kw)
	}
	if loc := strings.TrimSpace(q.Location); loc != "" {
		v.Set("location", loc)
	}
	if q.RemoteOnly {
		v.Set("remote", "true")
	}
	headers := map[string]string{"Authorization": "Token " + f.Keys.FindworkKey}
	if err := f.doJSON(ctx, http.MethodGet, "https://findwork.dev/api/jobs/?"+v.Encode(), nil, headers, &payload); err != nil {
		return nil, err
	}
	out := make([]Posting, 0, len(payload.Results))
	for _, j := range payload.Results {
		loc := j.Location
		if j.Remote {
			loc = remoteLocation(loc)
		}
		out = append(out, Posting{
			Job: Job{ExternalID: strconv.FormatInt(j.ID, 10), Title: j.Role, Location: loc, EmploymentType: j.Employment,
				Description: StripHTML(j.Text), URL: j.URL, PostedAt: parseTime(j.DatePosted)},
			Company: j.Company, Remote: j.Remote, Tags: j.Keywords,
		})
	}
	return out, nil
}

func html2text(s string) string { return strings.TrimSpace(StripHTML(s)) }

// fixMojibake repairs UTF-8 text that was decoded as Latin-1 somewhere upstream
// ("â\u0080\u0094" → "—"). Clean text is returned unchanged.
func fixMojibake(s string) string {
	if !strings.ContainsAny(s, "ÃÂâ") {
		return s
	}
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xFF {
			return s
		}
		b = append(b, byte(r))
	}
	if !utf8.Valid(b) {
		return s
	}
	return string(b)
}

// publisherName turns "www.naukri.com" into "Naukri".
func publisherName(src string) string {
	s := strings.ToLower(strings.TrimSpace(src))
	s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://"), "www.")
	if i := strings.IndexAny(s, "/."); i > 0 {
		s = s[:i]
	}
	switch s {
	case "":
		return ""
	case "linkedin":
		return "LinkedIn"
	case "naukri":
		return "Naukri"
	case "foundit", "monsterindia":
		return "Foundit"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
