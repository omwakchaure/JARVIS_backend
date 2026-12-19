package resume

import (
	"math"
	"regexp"
	"sort"
	"strings"
)

type Match struct {
	Score           int      `json:"score"`
	Verdict         string   `json:"verdict"`
	MatchedSkills   []string `json:"matched_skills"`
	MissingSkills   []string `json:"missing_skills"`
	ExtraSkills     []string `json:"extra_skills"`
	MissingKeywords []string `json:"missing_keywords"`
	SkillScore      int      `json:"skill_score"`
	KeywordScore    int      `json:"keyword_score"`
}

var stopwords = toSet(`a about above after again all also am an and any are as at be because been before being
below between both but by can could did do does doing down during each etc few for from further had has have having
he her here hers him his how i if in into is it its itself just me more most my no nor not now of off on once only or
other our ours out over own same she should so some such than that the their them then there these they this those
through to too under until up very was we were what when where which while who whom why will with would you your
yours job role team work working company candidate candidates experience years year strong ability looking join
including within across well new using use used able must preferred plus required requirements responsibilities
benefits apply position opportunity ideal skills knowledge understanding environment based help make build building
day days per time full part great good level we're you'll you're us etc.`)

var tokenRe = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+#.\-]{2,}`)

// MatchJob compares resume text against a job description.
func MatchJob(resumeText, jobText string) Match {
	resumeSkills := FlattenSkills(FindSkills(resumeText))
	jobSkills := FlattenSkills(FindSkills(jobText))
	have := map[string]bool{}
	for _, s := range resumeSkills {
		have[s] = true
	}
	want := map[string]bool{}
	m := Match{MatchedSkills: []string{}, MissingSkills: []string{}, ExtraSkills: []string{}, MissingKeywords: []string{}}
	for _, s := range jobSkills {
		want[s] = true
		if have[s] {
			m.MatchedSkills = append(m.MatchedSkills, s)
		} else {
			m.MissingSkills = append(m.MissingSkills, s)
		}
	}
	for _, s := range resumeSkills {
		if !want[s] {
			m.ExtraSkills = append(m.ExtraSkills, s)
		}
	}

	// Keyword overlap on the job's most frequent meaningful terms.
	resumeLower := strings.ToLower(resumeText)
	keywords := topTerms(jobText, 25)
	hit := 0
	for _, k := range keywords {
		if strings.Contains(resumeLower, k) {
			hit++
		} else if len(m.MissingKeywords) < 12 {
			m.MissingKeywords = append(m.MissingKeywords, k)
		}
	}

	m.SkillScore = 50
	if len(jobSkills) > 0 {
		m.SkillScore = int(math.Round(float64(len(m.MatchedSkills)) / float64(len(jobSkills)) * 100))
	}
	if len(keywords) > 0 {
		m.KeywordScore = int(math.Round(float64(hit) / float64(len(keywords)) * 100))
	}
	if len(jobSkills) > 0 {
		m.Score = int(math.Round(float64(m.SkillScore)*0.75 + float64(m.KeywordScore)*0.25))
	} else {
		m.Score = m.KeywordScore
	}
	switch {
	case m.Score >= 75:
		m.Verdict = "Strong match — apply with confidence"
	case m.Score >= 55:
		m.Verdict = "Good match — tailor a few keywords"
	case m.Score >= 35:
		m.Verdict = "Partial match — close the skill gaps first"
	default:
		m.Verdict = "Weak match"
	}
	return m
}

func topTerms(text string, n int) []string {
	counts := map[string]int{}
	for _, t := range tokenRe.FindAllString(strings.ToLower(text), -1) {
		t = strings.Trim(t, ".-")
		if len(t) < 3 || stopwords[t] {
			continue
		}
		counts[t]++
	}
	type kv struct {
		k string
		v int
	}
	var list []kv
	for k, v := range counts {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].v != list[j].v {
			return list[i].v > list[j].v
		}
		return list[i].k < list[j].k
	})
	var out []string
	for _, item := range list {
		if len(out) == n {
			break
		}
		out = append(out, item.k)
	}
	return out
}
