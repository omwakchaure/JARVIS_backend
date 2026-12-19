package jobfit

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"jarvis/backend/internal/resume"
)

// MinScore is the lowest score worth calling a "best fit".
const MinScore = 50

// Profile is what matching needs to know about a resume. Build it once per resume.
type Profile struct {
	Type     string
	Years    float64
	mentions map[string]int
	evidence map[string]float64 // skill -> 1 when used in real work, less when only listed
}

func NewProfile(text, resumeType string) Profile {
	p := Profile{Type: resumeType, Years: resume.ExperienceYears(text), mentions: resume.SkillMentions(text), evidence: map[string]float64{}}
	for skill, n := range p.mentions {
		p.evidence[skill] = 0.7
		if n >= 2 {
			p.evidence[skill] = 1
		}
	}
	return p
}

// MaxYears is the highest stated minimum experience that is still realistic.
func (p Profile) MaxYears() float64 { return math.Max(1, math.Ceil(p.Years)) }

type Job struct {
	Title, Description, Location, Salary string
	PostedAt                             *time.Time
}

// Fit explains how well a job suits a profile.
type Fit struct {
	Score    int      `json:"score"`
	Verdict  string   `json:"verdict"`
	Blocker  string   `json:"blocker"` // "", role, seniority, experience, location, campus, stale
	Reasons  []string `json:"reasons"`
	Concerns []string `json:"concerns"`
	Matched  []string `json:"matched_skills"`
	Missing  []string `json:"missing_skills"`
}

// Everyone lists these, so they say nothing about fit.
var trivial = map[string]bool{"Git": true, "GitHub": true, "GitLab": true, "VS Code": true, "Jira": true, "Agile": true,
	"Postman": true, "HTML": true, "CSS": true, "Figma": true, "Linux CLI": true, "R": true, "Responsive Design": true}

// Knowing one of a group is partial credit for another.
var related = [][]string{
	{"PostgreSQL", "MySQL", "Microsoft SQL Server", "SQLite", "Oracle", "SQL"},
	{"AWS", "GCP", "Azure"}, {"MongoDB", "DynamoDB", "Firebase"}, {"CI/CD", "GitHub Actions", "Jenkins"},
	{"React", "Vue", "Angular", "Svelte"}, {"Node.js", "Express", "NestJS"}, {"Redux", "Zustand"}, {"Docker", "Kubernetes"},
	{"REST APIs", "GraphQL"},
}

func (p Profile) credit(skill string) float64 {
	if c := p.evidence[skill]; c > 0 {
		return c
	}
	for _, g := range related {
		in, best := false, 0.0
		for _, s := range g {
			in = in || s == skill
			best = math.Max(best, p.evidence[s])
		}
		if in {
			if skill == "SQL" {
				return best
			}
			return best * 0.4
		}
	}
	return 0
}

func roleFit(resumeType string, r Role) float64 {
	switch r {
	case RoleOther:
		return 0
	case RoleSoftware:
		return 0.9
	}
	if string(r) == resumeType {
		return 1
	}
	switch {
	case resumeType == "full_stack" && (r == RoleFrontend || r == RoleBackend):
		return 0.95
	case r == RoleFullStack && (resumeType == "frontend" || resumeType == "backend"):
		return 0.8
	case resumeType == "general":
		return 0.7
	case resumeType == "devops" && r == RoleBackend, resumeType == "backend" && r == RoleDevOps:
		return 0.5
	}
	return 0.25
}

// Evaluate scores a job. A non-empty Blocker means it is not realistic whatever the skill overlap.
func Evaluate(p Profile, j Job) Fit {
	f := Fit{Reasons: []string{}, Concerns: []string{}, Matched: []string{}, Missing: []string{}}

	// Skills: title skills count most, then core stack, then everything else.
	inTitle := map[string]bool{}
	for _, s := range resume.FlattenSkills(resume.FindSkills(j.Title)) {
		inTitle[s] = true
	}
	type gap struct {
		name string
		w    float64
	}
	var hits, gaps []gap
	var total, got float64
	titleHit, titleMiss, useful := 0, 0, 0
	for cat, names := range resume.FindSkills(j.Title + "\n" + j.Description) {
		if cat == "soft_skills" {
			continue
		}
		for _, s := range names {
			w := 0.6
			switch cat {
			case "languages", "frontend", "backend", "databases":
				w = 1.5
			}
			if trivial[s] {
				w = 0.1
			}
			if inTitle[s] {
				w = 4
			}
			c := p.credit(s)
			total += w
			got += w * c
			if p.evidence[s] > 0 || c >= 0.7 { // c covers e.g. SQL when the resume says PostgreSQL
				if !trivial[s] {
					useful++
				}
				hits = append(hits, gap{s, w * c})
				if inTitle[s] {
					titleHit++
				}
			} else {
				if !trivial[s] {
					gaps = append(gaps, gap{s, w})
				}
				if inTitle[s] {
					titleMiss++
				}
			}
		}
	}
	for _, l := range []struct {
		in  []gap
		out *[]string
	}{{hits, &f.Matched}, {gaps, &f.Missing}} {
		in := l.in
		sort.Slice(in, func(a, b int) bool {
			if in[a].w != in[b].w {
				return in[a].w > in[b].w
			}
			return in[a].name < in[b].name
		})
		for _, g := range in {
			*l.out = append(*l.out, g.name)
		}
	}
	// Postings that name few skills are weak evidence either way, so pull them towards the middle.
	skill := (got + 0.4*3) / (total + 3)

	// Seniority.
	exp, yearsKnown := RequiredYears(j.Title + "\n" + j.Description)
	expFit := 0.6
	entry := IsEntry(j.Title)
	switch {
	case yearsKnown && exp > p.MaxYears():
		f.Blocker = "experience"
		f.Concerns = append(f.Concerns, fmt.Sprintf("Asks for %g+ years", exp))
	case IsSenior(j.Title) && p.Years < 4:
		f.Blocker = "seniority"
		f.Concerns = append(f.Concerns, "Senior-level title")
	case !yearsKnown && !entry && p.Years < 4 && seniorDescRe.MatchString(j.Description):
		f.Blocker = "seniority"
		f.Concerns = append(f.Concerns, "Wants a senior developer")
	case yearsKnown:
		expFit = 1
		if exp == 0 {
			f.Reasons = append(f.Reasons, "Open to freshers")
		} else {
			f.Reasons = append(f.Reasons, fmt.Sprintf("Asks for %g+ year", exp))
		}
	case entry:
		expFit = 1
		f.Reasons = append(f.Reasons, "Entry level")
	default:
		f.Concerns = append(f.Concerns, "Experience not stated")
	}

	role := ClassifyTitle(j.Title)
	rf := roleFit(p.Type, role)
	if rf >= 0.9 {
		f.Reasons = append(f.Reasons, "Right kind of role")
	}
	score := 100 * (0.6*skill + 0.22*rf + 0.18*expFit)

	// Location.
	switch ClassifyLocation(j.Location, j.Salary) {
	case ReachIndia:
		f.Reasons = append(f.Reasons, "Open to India")
		score += 4
	default: // only Indian jobs are wanted; "worldwide" listings don't count
		f.Blocker = "location"
		f.Concerns = append(f.Concerns, "Not an Indian job: "+j.Location)
	}

	if titleMiss > 0 && titleHit == 0 {
		f.Concerns = append(f.Concerns, "Main skill isn't on your resume")
		score = math.Min(score-10, 45)
	} else if titleMiss > 0 {
		f.Concerns = append(f.Concerns, "Title asks for a skill you don't list")
		score -= 12
	}
	if useful == 0 {
		f.Concerns = append(f.Concerns, "None of your main skills are mentioned")
		score = math.Min(score, 45)
	}
	if IsCampusOnly(j.Title) {
		f.Blocker = "campus"
		f.Concerns = append(f.Concerns, "Only for students of certain colleges")
	}
	if rf < 0.5 {
		score = math.Min(score, 45)
	}
	if IsIntern(j.Title) && p.Years >= 0.5 {
		f.Concerns = append(f.Concerns, "Internship")
		score -= 12
	}
	if j.PostedAt != nil {
		switch days := time.Since(*j.PostedAt).Hours() / 24; {
		case days > 180:
			f.Blocker = "stale"
			f.Concerns = append(f.Concerns, "Posted over 6 months ago")
		case days > 45:
			f.Concerns = append(f.Concerns, "Posted over 6 weeks ago")
			score -= 6
		}
	}
	if role == RoleOther {
		f.Blocker = "role"
		f.Concerns = append([]string{"Not a software development role"}, f.Concerns...)
	}

	if f.Blocker != "" {
		score = math.Min(score, 30)
	}
	f.Score = int(math.Round(math.Max(0, math.Min(100, score))))
	switch {
	case f.Blocker != "":
		f.Verdict = "Not a fit — " + lowerFirst(f.Concerns[0])
	case f.Score >= 75:
		f.Verdict = "Strong match"
	case f.Score >= 62:
		f.Verdict = "Good match"
	case f.Score >= MinScore:
		f.Verdict = "Worth a look"
	default:
		f.Verdict = "Weak match"
	}
	return f
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
