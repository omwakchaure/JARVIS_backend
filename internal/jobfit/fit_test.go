package jobfit

import (
	"testing"
	"time"
)

const cv = `Jane Doe
SKILLS
Languages: Java, JavaScript, TypeScript, Go
React, Next.js, Node.js, PostgreSQL, Redis, Docker, AWS
EXPERIENCE
Full Stack Developer - Acme | Next.js, React, TypeScript, Go, PostgreSQL, Redis, Docker | Feb 2026 - Present
Built features with React, Next.js, Node.js and PostgreSQL
EDUCATION
BE | 2022 - 2026`

func TestClassifyTitle(t *testing.T) {
	for title, want := range map[string]Role{
		"Senior Accountant":                               RoleOther,
		"Enterprise Account Executive, EU":                RoleOther,
		"Senior Sales Engineer - Majors (East)":           RoleOther,
		"Senior Fullstack Data Analyst":                   RoleOther,
		"Engineering Manager, Ads Product Catalogs":       RoleOther,
		"Sr. FPGA Engineer, Certification":                RoleOther,
		"Developer Advocate":                              RoleOther,
		"Mechanical / BIM Designer":                       RoleOther,
		"Full Stack Software Engineer - AI Finance Agent": RoleFullStack,
		"Software developer [Full stack]":                 RoleFullStack,
		"React JS Developer":                              RoleFrontend,
		"React Native Developer":                          RoleMobile,
		"Golang Developer":                                RoleBackend,
		"Software Development Engineer I":                 RoleSoftware,
		"QA Automation Engineer":                          RoleTech,
		"Software Engineer, Sales Tools":                  RoleSoftware,
	} {
		if got := ClassifyTitle(title); got != want {
			t.Errorf("ClassifyTitle(%q) = %s, want %s", title, got, want)
		}
	}
}

func TestRequiredYears(t *testing.T) {
	for text, want := range map[string]float64{
		"5+ years of professional experience, 2+ years with React": 5,
		"0-2 years experience":                                        0,
		"Minimum 3 to 5 yrs of hands-on work":                         3,
		"A company with 25 years of experience. 1 year of experience": 1,
	} {
		if got, ok := RequiredYears(text); !ok || got != want {
			t.Errorf("RequiredYears(%q) = %v, %v; want %v", text, got, ok, want)
		}
	}
	if _, ok := RequiredYears("We were founded 10 years ago"); ok {
		t.Error("company age is not a requirement")
	}
}

func TestClassifyLocation(t *testing.T) {
	for loc, want := range map[string]Reach{
		"USA (Remote)": ReachElsewhere, "Indiana, USA": ReachElsewhere, "Pune, India": ReachIndia, "Remote": ReachWorldwide,
		"Worldwide (Remote)": ReachWorldwide, "APAC (Remote)": ReachWorldwide, "India, Algeria, Angola +104 more (Remote)": ReachWorldwide,
		"Pune, Mumbai, Delhi, Noida, Hyderabad": ReachIndia, "Bangladesh, India, Pakistan (Remote)": ReachIndia, "Austria, Belgium +9 more (Remote)": ReachUnclear, "": ReachUnclear,
	} {
		if got := ClassifyLocation(loc, ""); got != want {
			t.Errorf("ClassifyLocation(%q) = %s, want %s", loc, got, want)
		}
	}
}

func TestEvaluate(t *testing.T) {
	p := NewProfile(cv, "full_stack")
	if p.MaxYears() < 1 {
		t.Fatalf("years = %v", p.Years)
	}
	desc := "We use React, Next.js, Node.js, TypeScript and PostgreSQL. 0-1 years experience."
	good := Evaluate(p, Job{Title: "Junior Full Stack Developer", Description: desc, Location: "India (Remote)"})
	if good.Blocker != "" || good.Score < 75 {
		t.Errorf("good job: %+v", good)
	}
	old := time.Now().AddDate(-2, 0, 0)
	for want, j := range map[string]Job{
		"role":      {Title: "Senior Accountant", Description: desc, Location: "India"},
		"campus":    {Title: "BITS Pilani - Software Engineering Intern", Description: desc, Location: "India"},
		"location":  {Title: "Full Stack Developer", Description: desc, Location: "USA (Remote)"},
		"stale":     {Title: "Full Stack Developer", Description: desc, Location: "India", PostedAt: &old},
		"seniority": {Title: "Lead Full Stack Developer", Description: "React", Location: "India"},
	} {
		if f := Evaluate(p, j); f.Blocker != want || f.Score > 30 {
			t.Errorf("%s: got blocker %q score %d", want, f.Blocker, f.Score)
		}
	}
	php := Evaluate(p, Job{Title: "PHP Laravel Developer", Description: "PHP, Laravel, MySQL", Location: "India"})
	if php.Score >= MinScore {
		t.Errorf("wrong main stack should fall below the cut-off: %+v", php)
	}
	java := Evaluate(p, Job{Title: "Java Developer", Description: "Java", Location: "India"})
	react := Evaluate(p, Job{Title: "React Developer", Description: "React", Location: "India"})
	if react.Score <= java.Score {
		t.Errorf("a skill used at work should beat one that is only listed: react %d java %d", react.Score, java.Score)
	}
}
