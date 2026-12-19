package connectors

import "testing"

func TestDetect(t *testing.T) {
	cases := map[string]Source{
		"https://boards.greenhouse.io/stripe":                    {"greenhouse", "stripe"},
		"job-boards.greenhouse.io/vercel/jobs/123":               {"greenhouse", "vercel"},
		"https://boards.greenhouse.io/embed/job_board?for=figma": {"greenhouse", "figma"},
	}
	for in, want := range cases {
		got, err := Detect(in)
		if err != nil || got != want {
			t.Errorf("Detect(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"https://example.com/careers", "https://jobs.lever.co/acme", "https://jobs.ashbyhq.com/linear"} {
		if _, err := Detect(in); err == nil {
			t.Errorf("expected unsupported provider for %q", in)
		}
	}
}

func TestStripHTML(t *testing.T) {
	got := StripHTML("<p>Hello &amp; welcome</p><ul><li>Go</li><li>SQL</li></ul>")
	if got != "Hello & welcome\n\n"+string(rune(0x2022))+" Go\n"+string(rune(0x2022))+" SQL" {
		t.Errorf("got %q", got)
	}
}
