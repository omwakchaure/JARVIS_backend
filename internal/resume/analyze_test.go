package resume

import (
	"os"
	"strings"
	"testing"
)

const sample = `Jane Doe
jane.doe@example.com | +1 415 555 0134 | linkedin.com/in/janedoe | github.com/janedoe

SUMMARY
Full stack engineer building fast web products with React, Next.js and Go.

WORK EXPERIENCE
Senior Software Engineer, Acme Corp — Jan 2020 – Present
• Built a Next.js dashboard used by 12,000 customers, cutting support tickets by 30%
• Led migration of 14 services from Node.js to Go (Gin), reducing p95 latency from 420ms to 90ms
• Designed PostgreSQL schemas and Redis caching for a REST API serving 2M requests/day
• Responsible for code reviews
Software Engineer, Beta Ltd — 2017 - 2019
• Shipped React Native app to 50k users
• Automated CI/CD with GitHub Actions and Docker on AWS

SKILLS
TypeScript, JavaScript, Go, Python, React, Next.js, Tailwind CSS, PostgreSQL, Redis, Docker, Kubernetes, AWS, Jest, Playwright, Git

EDUCATION
B.Sc. Computer Science, State University, 2013 - 2017
`

func TestAnalyze(t *testing.T) {
	a := Analyze(sample)
	if a.Contact.Email != "jane.doe@example.com" || a.Contact.Phone == "" || a.Contact.LinkedIn == "" || a.Contact.GitHub == "" {
		t.Fatalf("contact not detected: %+v", a.Contact)
	}
	for _, want := range []string{"summary", "experience", "skills", "education"} {
		if !contains(a.SectionsFound, want) {
			t.Errorf("section %q not found in %v", want, a.SectionsFound)
		}
	}
	all := FlattenSkills(a.Skills)
	for _, want := range []string{"Go", "React", "Next.js", "PostgreSQL", "CI/CD", "React Native", "Gin"} {
		if !contains(all, want) {
			t.Errorf("skill %q not detected in %v", want, all)
		}
	}
	if contains(all, "C") || contains(all, "R") {
		t.Errorf("false positive single-letter language in %v", all)
	}
	if a.Stats.BulletCount != 6 || a.Stats.QuantifiedBullets < 4 {
		t.Errorf("bullets: %+v", a.Stats)
	}
	if a.Stats.ExperienceYears < 8 {
		t.Errorf("experience years = %v", a.Stats.ExperienceYears)
	}
	if a.SuggestedType != "full_stack" {
		t.Errorf("suggested type = %s", a.SuggestedType)
	}
	if a.Score < 60 || a.Score > 100 {
		t.Errorf("score = %d (%+v)", a.Score, a.Breakdown)
	}
	if !contains(a.Stats.WeakPhrases, "responsible for") {
		t.Errorf("weak phrase not detected")
	}
	t.Logf("score=%d rating=%s years=%v breakdown=%+v", a.Score, a.Rating, a.Stats.ExperienceYears, a.Breakdown)
}

func TestGoIsNotEnglishGo(t *testing.T) {
	s := FlattenSkills(FindSkills("I like to go hiking. Let's go."))
	if contains(s, "Go") {
		t.Fatalf("plain English 'go' detected as Go: %v", s)
	}
}

func TestMatchJob(t *testing.T) {
	job := "We are hiring a Backend Engineer with Go, PostgreSQL, Kafka and Kubernetes. Experience with gRPC is a plus. You will design APIs and observability."
	m := MatchJob(sample, job)
	if !contains(m.MatchedSkills, "Go") || !contains(m.MatchedSkills, "PostgreSQL") || !contains(m.MissingSkills, "Kafka") {
		t.Fatalf("unexpected match: %+v", m)
	}
	if m.Score <= 0 || m.Score > 100 {
		t.Fatalf("score = %d", m.Score)
	}
}

func TestDocxText(t *testing.T) {
	xml := `<w:document xmlns:w="x"><w:body><w:p><w:r><w:t>Hello</w:t></w:r><w:r><w:tab/><w:t>World</w:t></w:r></w:p><w:p><w:r><w:t>Line 2</w:t></w:r></w:p></w:body></w:document>`
	got, err := docxText(strings.NewReader(xml))
	if err != nil || Normalize(got) != "Hello World\nLine 2" {
		t.Fatalf("got %q err %v", got, err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestExtractFixtures(t *testing.T) {
	for _, name := range []string{"sample.pdf", "sample.docx"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		text, err := ExtractText(name, data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		lines := strings.Split(text, "\n")
		if len(lines) < 8 || lines[0] != "Jane Doe" || lines[2] != "EXPERIENCE" {
			t.Fatalf("%s: lines not preserved: %q", name, lines)
		}
		if a := Analyze(text); a.Contact.Email != "jane@example.com" || len(a.SectionsFound) < 3 {
			t.Errorf("%s: analysis off: email=%q sections=%v", name, a.Contact.Email, a.SectionsFound)
		}
	}
}
