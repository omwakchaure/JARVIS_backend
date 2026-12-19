// Package resume extracts text from resume files and scores them with
// transparent, offline heuristics (no paid API required).
package resume

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type ScorePart struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Score  int    `json:"score"`
	Max    int    `json:"max"`
	Detail string `json:"detail"`
}

type Contact struct {
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	LinkedIn string `json:"linkedin"`
	GitHub   string `json:"github"`
	Website  string `json:"website"`
}

type Stats struct {
	WordCount         int      `json:"word_count"`
	BulletCount       int      `json:"bullet_count"`
	QuantifiedBullets int      `json:"quantified_bullets"`
	ActionBullets     int      `json:"action_bullets"`
	WeakPhrases       []string `json:"weak_phrases"`
	EstimatedPages    float64  `json:"estimated_pages"`
	ExperienceYears   float64  `json:"experience_years"`
	ReadingMinutes    float64  `json:"reading_minutes"`
}

type Suggestion struct {
	Severity string `json:"severity"` // high | medium | low
	Area     string `json:"area"`
	Message  string `json:"message"`
}

type Analysis struct {
	Score           int                 `json:"score"`
	Rating          string              `json:"rating"`
	Breakdown       []ScorePart         `json:"breakdown"`
	SuggestedType   string              `json:"suggested_type"`
	Skills          map[string][]string `json:"skills"`
	SkillCount      int                 `json:"skill_count"`
	SectionsFound   []string            `json:"sections_found"`
	SectionsMissing []string            `json:"sections_missing"`
	Contact         Contact             `json:"contact"`
	Stats           Stats               `json:"stats"`
	Strengths       []string            `json:"strengths"`
	Suggestions     []Suggestion        `json:"suggestions"`
	AnalyzedAt      string              `json:"analyzed_at"`
}

var sectionKeywords = []struct {
	Key   string
	Words []string
}{
	{"summary", []string{"summary", "profile", "objective", "about me", "about"}},
	{"experience", []string{"experience", "employment", "work history", "professional background", "internship", "internships"}},
	{"education", []string{"education", "academic", "qualifications"}},
	{"skills", []string{"skills", "technologies", "tech stack", "technical proficiencies", "competencies", "toolkit"}},
	{"projects", []string{"projects", "portfolio", "personal projects", "side projects"}},
	{"certifications", []string{"certifications", "certificates", "licenses", "courses"}},
	{"achievements", []string{"achievements", "awards", "honors", "accomplishments"}},
}

var coreSections = []string{"summary", "experience", "education", "skills", "projects"}

var actionVerbs = toSet(`accelerated achieved architected automated boosted built championed collaborated
configured consolidated created cut debugged decreased delivered deployed designed developed directed drove
eliminated enabled engineered established expanded implemented improved increased integrated introduced launched
led maintained managed mentored migrated modernized optimized orchestrated owned pioneered prototyped rebuilt
redesigned reduced refactored resolved revamped scaled shipped simplified spearheaded streamlined strengthened
transformed upgraded wrote coordinated analyzed authored conducted contributed`)

var weakPhrases = []string{"responsible for", "worked on", "helped with", "assisted in", "assisted with", "involved in",
	"duties included", "tasks included", "various", "etc.", "hard-working", "team player", "go-getter", "detail-oriented"}

var (
	emailRe    = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	phoneRe    = regexp.MustCompile(`(?:\+?\d{1,3}[\s.\-]?)?(?:\(?\d{2,5}\)?[\s.\-]?)?\d{3,5}[\s.\-]?\d{3,5}`)
	linkedinRe = regexp.MustCompile(`(?i)(?:https?://)?(?:[a-z]{2,3}\.)?linkedin\.com/in/[\w\-%]+/?`)
	githubRe   = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?github\.com/[\w\-]+/?`)
	urlRe      = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?[a-z0-9\-]+\.(?:dev|io|me|com|app|site|tech|in|co)(?:/[\w\-./]*)?`)
	bulletRe   = regexp.MustCompile(`^(?:[•●▪◦‣∙·\x{F0B7}\x{F0A7}\x{F0D8}\-\*–»➢✓]|\d{1,2}[.)])\s*`)
	numberRe   = regexp.MustCompile(`(?i)\d+(?:[.,]\d+)?\s*(?:%|x\b|k\b|m\b|\+|ms\b|s\b)|[$€£₹]\s?\d|\b\d{2,}\b|\b\d+\s+(?:users|customers|clients|engineers|people|services|teams|projects|countries|requests)`)
	wordRe     = regexp.MustCompile(`[\pL\pN][\pL\pN'+#.\-]*`)
	month      = `(?:jan|feb|mar|apr|may|jun|jul|aug|sep|sept|oct|nov|dec)[a-z]*\.?,?\s*`
	rangeRe    = regexp.MustCompile(`(?i)(?:` + month + `|\d{1,2}/)?((?:19|20)\d{2})\s*(?:-|–|—|to|until)\s*(?:` + month + `|\d{1,2}/)?((?:19|20)\d{2}|present|current|now|today|date)`)
)

func toSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// Analyze scores resume text and returns structured feedback.
func Analyze(text string) Analysis {
	text = Normalize(text)
	lines := strings.Split(text, "\n")
	sections := splitSections(lines)
	words := wordRe.FindAllString(text, -1)

	a := Analysis{
		Skills:     FindSkills(text),
		Contact:    findContact(text),
		AnalyzedAt: time.Now().UTC().Format(time.RFC3339),
	}
	for _, list := range a.Skills {
		a.SkillCount += len(list)
	}
	for _, s := range sectionKeywords {
		if _, ok := sections[s.Key]; ok {
			a.SectionsFound = append(a.SectionsFound, s.Key)
		}
	}
	for _, key := range coreSections {
		if _, ok := sections[key]; !ok {
			a.SectionsMissing = append(a.SectionsMissing, key)
		}
	}

	// Bullet/impact stats.
	st := Stats{WordCount: len(words)}
	lowerText := strings.ToLower(text)
	for _, line := range lines {
		isBullet := bulletRe.MatchString(line)
		body := strings.TrimSpace(bulletRe.ReplaceAllString(line, ""))
		// Lines in the experience/projects area that start with a verb count as bullets too.
		first := strings.ToLower(strings.Trim(firstWord(body), ",.:;"))
		startsWithVerb := actionVerbs[first]
		if !isBullet && !(startsWithVerb && len(strings.Fields(body)) >= 5) {
			continue
		}
		if len(strings.Fields(body)) < 3 {
			continue
		}
		st.BulletCount++
		if startsWithVerb {
			st.ActionBullets++
		}
		if numberRe.MatchString(body) {
			st.QuantifiedBullets++
		}
	}
	for _, p := range weakPhrases {
		if strings.Contains(lowerText, p) {
			st.WeakPhrases = append(st.WeakPhrases, p)
		}
	}
	st.EstimatedPages = round1(float64(st.WordCount) / 450)
	st.ReadingMinutes = round1(float64(st.WordCount) / 230)
	expText := sections["experience"]
	if expText == "" {
		expText = text
	}
	st.ExperienceYears = estimateYears(expText)
	a.Stats = st

	a.SuggestedType = suggestType(a.Skills)
	a.Breakdown = score(a)
	for _, p := range a.Breakdown {
		a.Score += p.Score
	}
	a.Rating = rating(a.Score)
	a.Strengths, a.Suggestions = feedback(a)
	return a
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

// splitSections maps section key -> the text under its heading.
func splitSections(lines []string) map[string]string {
	out := map[string]string{}
	current := ""
	var buf []string
	flush := func() {
		if current != "" {
			out[current] += strings.Join(buf, "\n") + "\n"
		}
		buf = nil
	}
	for _, line := range lines {
		if key := headingKey(line); key != "" {
			flush()
			current = key
			if _, ok := out[key]; !ok {
				out[key] = ""
			}
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return out
}

func headingKey(line string) string {
	clean := strings.ToLower(strings.Trim(strings.TrimSpace(line), ":-–—|#*•=_ "))
	if clean == "" || len(clean) > 40 || len(strings.Fields(clean)) > 4 {
		return ""
	}
	if clean[0] >= '0' && clean[0] <= '9' || strings.HasSuffix(strings.TrimSpace(line), ".") {
		return ""
	}
	for _, s := range sectionKeywords {
		for _, w := range s.Words {
			if clean == w || strings.HasPrefix(clean, w+" ") || strings.HasSuffix(clean, " "+w) || strings.Contains(clean, " "+w+" ") {
				return s.Key
			}
		}
	}
	return ""
}

func findContact(text string) Contact {
	c := Contact{
		Email:    emailRe.FindString(text),
		LinkedIn: linkedinRe.FindString(text),
		GitHub:   githubRe.FindString(text),
	}
	for _, m := range phoneRe.FindAllString(text, 20) {
		digits := 0
		for _, r := range m {
			if r >= '0' && r <= '9' {
				digits++
			}
		}
		// Year ranges like "2019 - 2023" are 8 digits; real phones have 10+.
		if digits >= 10 && digits <= 15 {
			c.Phone = strings.TrimSpace(m)
			break
		}
	}
	for _, m := range urlRe.FindAllString(text, 20) {
		lm := strings.ToLower(m)
		if strings.Contains(lm, "linkedin.") || strings.Contains(lm, "github.com") || strings.Contains(lm, "@") ||
			(c.Email != "" && strings.Contains(strings.ToLower(c.Email), lm)) {
			continue
		}
		c.Website = m
		break
	}
	return c
}

// monthRangeRe is rangeRe with the month names captured.
var monthRangeRe = regexp.MustCompile(`(?i)(?:(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?,?\s*|(\d{1,2})/)?((?:19|20)\d{2})\s*(?:-|–|—|to|until)\s*(?:(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?,?\s*|(\d{1,2})/)?((?:19|20)\d{2}|present|current|now|today|date)`)

func monthIndex(name, num string) int {
	if name != "" {
		return strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", strings.ToLower(name)) / 3
	}
	if n, err := strconv.Atoi(num); err == nil && n >= 1 && n <= 12 {
		return n - 1
	}
	return 0
}

// estimateYears merges date ranges (e.g. "Feb 2026 – Present") into total years, to one decimal.
func estimateYears(text string) float64 { return estimateYearsAt(text, time.Now()) }

func estimateYearsAt(text string, now time.Time) float64 {
	type span struct{ start, end int } // in months
	cur := now.Year()*12 + int(now.Month()) - 1
	var spans []span
	for _, m := range monthRangeRe.FindAllStringSubmatch(text, -1) {
		y, _ := strconv.Atoi(m[3])
		sp := span{y*12 + monthIndex(m[1], m[2]), cur}
		if ey, err := strconv.Atoi(m[6]); err == nil {
			sp.end = min(ey*12+monthIndex(m[4], m[5]), cur)
		}
		if y < 1970 || sp.end < sp.start || sp.end-sp.start > 45*12 {
			continue
		}
		spans = append(spans, sp)
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	total, until := 0, 0
	for _, s := range spans {
		if s.end > until {
			total += s.end - max(s.start, until)
			until = s.end
		}
	}
	return math.Round(float64(total)/12*10) / 10
}

// ExperienceYears estimates total work experience from a resume's experience section.
func ExperienceYears(text string) float64 {
	sections := splitSections(strings.Split(Normalize(text), "\n"))
	return estimateYears(sections["experience"])
}

func suggestType(skills map[string][]string) string {
	fe := len(skills["frontend"])
	be := len(skills["backend"]) + len(skills["databases"])
	data := len(skills["data_ml"])
	ops := len(skills["cloud_devops"])
	mobile := len(skills["mobile"])
	switch {
	case mobile >= 3 && mobile >= fe && mobile >= be:
		return "mobile"
	case data >= 4 && data > fe && data > be:
		return "data"
	case ops >= 6 && ops > fe && ops > be:
		return "devops"
	case fe >= 3 && be >= 3, fe >= 2 && be >= 2 && fe*3 >= be && be*3 >= fe:
		return "full_stack"
	case fe > be:
		return "frontend"
	case be > 0:
		return "backend"
	}
	return "general"
}

func score(a Analysis) []ScorePart {
	c := a.Contact
	contact := 0
	var have []string
	if c.Email != "" {
		contact += 5
		have = append(have, "email")
	}
	if c.Phone != "" {
		contact += 4
		have = append(have, "phone")
	}
	if c.LinkedIn != "" {
		contact += 3
		have = append(have, "LinkedIn")
	}
	if c.GitHub != "" || c.Website != "" {
		contact += 3
		have = append(have, "GitHub/portfolio")
	}

	weights := map[string]int{"experience": 8, "skills": 7, "education": 5, "projects": 3, "summary": 2}
	sections := 0
	for _, s := range a.SectionsFound {
		sections += weights[s]
	}

	skills := int(math.Min(20, math.Round(float64(a.SkillCount)*1.6)))

	st := a.Stats
	impact := 0
	impactDetail := "No bullet points detected"
	if st.BulletCount > 0 {
		q := float64(st.QuantifiedBullets) / float64(st.BulletCount)
		v := float64(st.ActionBullets) / float64(st.BulletCount)
		impact = int(math.Round(math.Min(1, q/0.5)*12 + math.Min(1, v/0.7)*8))
		impactDetail = fmt.Sprintf("%d of %d bullets quantified, %d start with an action verb", st.QuantifiedBullets, st.BulletCount, st.ActionBullets)
	}

	length := 0
	switch {
	case st.WordCount >= 350 && st.WordCount <= 900:
		length = 10
	case st.WordCount >= 200 && st.WordCount <= 1200:
		length = 6
	case st.WordCount > 0:
		length = 2
	}
	if st.BulletCount >= 6 {
		length += 5
	} else if st.BulletCount >= 3 {
		length += 3
	}
	length += int(math.Max(0, float64(5-len(st.WeakPhrases)*2)))

	return []ScorePart{
		{"contact", "Contact details", contact, 15, joinOr(have, "No contact details found")},
		{"sections", "Structure & sections", sections, 25, fmt.Sprintf("Found: %s", joinOr(a.SectionsFound, "none"))},
		{"skills", "Skills coverage", skills, 20, fmt.Sprintf("%d recognised skills", a.SkillCount)},
		{"impact", "Impact & achievements", impact, 20, impactDetail},
		{"readability", "Length & readability", length, 20, fmt.Sprintf("%d words (~%.1f pages), %d weak phrases", st.WordCount, st.EstimatedPages, len(st.WeakPhrases))},
	}
}

func joinOr(items []string, empty string) string {
	if len(items) == 0 {
		return empty
	}
	return strings.Join(items, ", ")
}

func rating(score int) string {
	switch {
	case score >= 85:
		return "Excellent"
	case score >= 70:
		return "Strong"
	case score >= 55:
		return "Good"
	case score >= 40:
		return "Needs work"
	}
	return "Weak"
}

func feedback(a Analysis) (strengths []string, out []Suggestion) {
	c, st := a.Contact, a.Stats
	add := func(sev, area, msg string) { out = append(out, Suggestion{sev, area, msg}) }

	if c.Email == "" {
		add("high", "contact", "Add a professional email address near the top.")
	}
	if c.Phone == "" {
		add("medium", "contact", "Add a phone number so recruiters can reach you quickly.")
	}
	if c.LinkedIn == "" {
		add("medium", "contact", "Add your LinkedIn profile URL (linkedin.com/in/…).")
	}
	if c.GitHub == "" && c.Website == "" {
		add("medium", "contact", "Link a GitHub profile or portfolio — engineering recruiters check them.")
	}
	for _, s := range a.SectionsMissing {
		sev := "medium"
		if s == "experience" || s == "skills" {
			sev = "high"
		}
		if s == "summary" || s == "projects" {
			sev = "low"
		}
		add(sev, "structure", fmt.Sprintf("Add a clearly titled \"%s\" section so ATS parsers can find it.", strings.Title(s)))
	}
	if a.SkillCount < 8 {
		add("high", "skills", "List more concrete technologies (languages, frameworks, databases, cloud) — only "+strconv.Itoa(a.SkillCount)+" were recognised.")
	}
	if st.BulletCount < 4 {
		add("high", "impact", "Describe experience with bullet points: one achievement per line.")
	} else {
		if ratio := float64(st.QuantifiedBullets) / float64(st.BulletCount); ratio < 0.4 {
			add("high", "impact", fmt.Sprintf("Only %d%% of bullets contain numbers. Add metrics: %% improvements, users, latency, revenue, time saved.", int(ratio*100)))
		}
		if ratio := float64(st.ActionBullets) / float64(st.BulletCount); ratio < 0.6 {
			add("medium", "impact", "Start bullets with strong action verbs (Built, Led, Reduced, Shipped…) instead of descriptions.")
		}
	}
	if len(st.WeakPhrases) > 0 {
		add("medium", "wording", "Replace weak phrases: \""+strings.Join(st.WeakPhrases, "\", \"")+"\" — say what you achieved instead.")
	}
	switch {
	case st.WordCount < 250:
		add("high", "length", "The resume is very short. Aim for 400–800 words with concrete achievements.")
	case st.WordCount > 1100:
		add("medium", "length", "The resume is long. Trim to the most relevant 1–2 pages; cut older or unrelated roles.")
	}

	if a.Score >= 70 {
		strengths = append(strengths, "Overall well-structured resume")
	}
	if c.Email != "" && c.Phone != "" && c.LinkedIn != "" {
		strengths = append(strengths, "Complete contact details")
	}
	if a.SkillCount >= 15 {
		strengths = append(strengths, fmt.Sprintf("Broad skill set (%d technologies)", a.SkillCount))
	}
	if st.BulletCount > 0 && float64(st.QuantifiedBullets)/float64(st.BulletCount) >= 0.5 {
		strengths = append(strengths, "Achievements are backed by numbers")
	}
	if st.BulletCount > 0 && float64(st.ActionBullets)/float64(st.BulletCount) >= 0.7 {
		strengths = append(strengths, "Bullets lead with strong action verbs")
	}
	if len(a.SectionsMissing) == 0 {
		strengths = append(strengths, "All core sections present")
	}
	if st.ExperienceYears >= 1 {
		strengths = append(strengths, fmt.Sprintf("About %.0f years of dated experience detected", st.ExperienceYears))
	}

	rank := map[string]int{"high": 0, "medium": 1, "low": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Severity] < rank[out[j].Severity] })
	return strengths, out
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
