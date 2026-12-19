package connectors

import "testing"

func TestDetect(t *testing.T) {
	cases := map[string]Source{
		"https://boards.greenhouse.io/stripe":                    {"greenhouse", "stripe"},
		"job-boards.greenhouse.io/vercel/jobs/123":               {"greenhouse", "vercel"},
		"https://boards.greenhouse.io/embed/job_board?for=figma": {"greenhouse", "figma"},
		"https://jobs.lever.co/netflix":                          {"lever", "netflix"},
		"https://jobs.eu.lever.co/acme/abc":                      {"lever-eu", "acme"},
		"https://jobs.ashbyhq.com/linear":                        {"ashby", "linear"},
		"https://careers.smartrecruiters.com/Visa":               {"smartrecruiters", "Visa"},
	}
	for in, want := range cases {
		got, err := Detect(in)
		if err != nil || got != want {
			t.Errorf("Detect(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := Detect("https://example.com/careers"); err == nil {
		t.Error("expected unknown provider")
	}
}

func TestStripHTML(t *testing.T) {
	got := StripHTML("<p>Hello &amp; welcome</p><ul><li>Go</li><li>SQL</li></ul>")
	if got != "Hello & welcome\n\n• Go\n• SQL" {
		t.Errorf("got %q", got)
	}
}
