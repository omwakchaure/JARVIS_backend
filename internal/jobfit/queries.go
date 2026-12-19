package jobfit

import "sort"

// Skills that make a useful search term, with the wording job sites use.
var searchable = map[string]string{
	"React": "react", "Next.js": "next.js", "Node.js": "node.js", "Go": "golang", "Angular": "angular", "Vue": "vue",
	"Python": "python", "Django": "django", "Java": "java", "Spring Boot": "spring boot", ".NET": ".net", "PHP": "php",
	"Laravel": "laravel", "Rails": "ruby on rails", "Flutter": "flutter", "React Native": "react native",
	"Android": "android", "iOS": "ios", "Kubernetes": "kubernetes",
}

var roleQuery = map[string]string{
	"full_stack": "full stack", "frontend": "frontend", "backend": "backend", "mobile": "mobile developer",
	"data": "data engineer", "devops": "devops",
}

// SearchQueries returns a few searches: the role, the two or three most-used skills, then "software engineer".
func (p Profile) SearchQueries() []string {
	var out []string
	if q := roleQuery[p.Type]; q != "" {
		out = append(out, q)
	}
	var skills []string
	for s := range p.evidence {
		if searchable[s] != "" {
			skills = append(skills, s)
		}
	}
	sort.Slice(skills, func(i, j int) bool {
		a, b := p.mentions[skills[i]], p.mentions[skills[j]]
		if a != b {
			return a > b
		}
		return skills[i] < skills[j]
	})
	for _, s := range skills[:min(3, len(skills))] {
		out = append(out, searchable[s])
	}
	return append(out, "software engineer")
}
