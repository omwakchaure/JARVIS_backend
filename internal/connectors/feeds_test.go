package connectors

import "testing"

func TestDetectMoreBoards(t *testing.T) {
	cases := map[string]Source{
		"https://apply.workable.com/huggingface/":                       {"workable", "huggingface"},
		"https://apply.workable.com/api/v1/widget/accounts/huggingface": {"workable", "huggingface"},
		"https://acme.workable.com":                                     {"workable", "acme"},
		"https://tellent.recruitee.com/o/gtm-engineer":                  {"recruitee", "tellent"},
		"acme.breezy.hr/p/123":                                          {"breezy", "acme"},
	}
	for in, want := range cases {
		got, err := Detect(in)
		if err != nil || got != want {
			t.Errorf("Detect(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}

func TestMatcher(t *testing.T) {
	p := func(title, loc, desc string, remote bool, tags ...string) Posting {
		return Posting{Job: Job{Title: title, Location: loc, Description: desc}, Remote: remote, Tags: tags}
	}
	m := newMatcher(Query{Keywords: "React developer"}, false)
	if !m.keep(p("Senior Frontend Engineer", "", "We use React and TypeScript", true)) {
		t.Error("generic word 'developer' should not be required")
	}
	if m.keep(p("Backend Engineer", "", "Go and Postgres", true)) {
		t.Error("job without React should be filtered")
	}
	if m.keep(p("Reactor physicist", "", "nuclear", false)) {
		t.Error("'react' must match whole words only")
	}
	if !newMatcher(Query{Keywords: "c++"}, false).keep(p("C++ Engineer", "", "", false)) {
		t.Error("c++ should match")
	}
	if !newMatcher(Query{Keywords: "software engineer"}, false).keep(p("Software Engineer II", "", "", false)) {
		t.Error("all-generic query should match on title")
	}
	loc := newMatcher(Query{Keywords: "go", Location: "India"}, false)
	if !loc.keep(p("Go dev", "Bengaluru, India", "", false)) || !loc.keep(p("Go dev", "Pune", "", false)) {
		t.Error("location India should keep jobs in Indian cities")
	}
	if loc.keep(p("Go dev", "Worldwide (Remote)", "", true)) || loc.keep(p("Go dev", "India, Chad, Peru, Cuba, Fiji, Mali (Remote)", "", true)) {
		t.Error("location India should drop worldwide jobs")
	}
	if loc.keep(p("Go dev", "Brazil (Remote)", "", true)) {
		t.Error("a Brazil-only remote job should not match India")
	}
	if loc.keep(p("Go dev", "Berlin", "", false)) {
		t.Error("Berlin should not match India")
	}
	if newMatcher(Query{Keywords: "go", RemoteOnly: true}, false).keep(p("Go dev", "Berlin", "", false)) {
		t.Error("remote-only should drop on-site jobs")
	}
	if !newMatcher(Query{Keywords: "go", Location: "Pune"}, true).keep(p("Anything", "Mumbai", "", false)) {
		t.Error("server-filtered feeds skip local filtering")
	}
}

func TestHelpers(t *testing.T) {
	if got := fixMojibake("Engineer \u00e2\u0080\u0094 Kubernetes"); got != "Engineer — Kubernetes" {
		t.Errorf("fixMojibake = %q", got)
	}
	if got := fixMojibake("Zürich — ok"); got != "Zürich — ok" {
		t.Errorf("fixMojibake changed clean text: %q", got)
	}
	if got := coreKeywords("React Developer"); got != "React" {
		t.Errorf("coreKeywords = %q", got)
	}
	if got := coreKeywords("senior engineer"); got != "senior engineer" {
		t.Errorf("coreKeywords = %q", got)
	}
	if got := shortLocation("A, B, C, D, E, F (Remote)"); got != "A, B, C +3 more (Remote)" {
		t.Errorf("shortLocation = %q", got)
	}
	if got := salaryRange(78000, 95000, "eur", "year"); got != "EUR 78k – 95k / year" {
		t.Errorf("salaryRange = %q", got)
	}
	if got := salaryRange(0, 120000, "", ""); got != "up to 120k" {
		t.Errorf("salaryRange = %q", got)
	}
	if got := salaryRange(1500000, 2500000, "INR", "YEAR"); got != "INR 1.5M – 2.5M / year" {
		t.Errorf("salaryRange = %q", got)
	}
	for in, want := range map[string]string{"www.naukri.com": "Naukri", "linkedin.com": "LinkedIn", "https://indeed.com/x": "Indeed", "": ""} {
		if got := publisherName(in); got != want {
			t.Errorf("publisherName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFullStackSearchDropsUnrelatedRoles(t *testing.T) {
	m := newMatcher(Query{Keywords: "full stack developer", Location: "Pune"}, false)
	job := func(title, loc, desc string) Posting {
		return Posting{Job: Job{Title: title, Location: loc, Description: desc}, Remote: true}
	}
	if m.keep(job("Senior Accountant", "Worldwide (Remote)", "Full-time role. Our stack is NetSuite. Full stack of duties")) {
		t.Error("accountant must not match")
	}
	if m.keep(job("Software Engineer", "Worldwide (Remote)", "Full-time. Modern stack.")) {
		t.Error("separate words 'full' and 'stack' must not match")
	}
	if !m.keep(job("Software Engineer", "India (Remote)", "A full-stack role")) {
		t.Error("remote-in-India software role mentioning full-stack should match a Pune search")
	}
	if got := shortLocation("Albania, Brazil, Chile, India, Peru, Spain (Remote)"); got != "India, Brazil, Chile +3 more (Remote)" {
		t.Errorf("shortLocation = %q", got)
	}
}
