package resume

import (
	"regexp"
	"sort"
	"strings"
)

// Skill categories, in display order.
var Categories = []string{"languages", "frontend", "backend", "databases", "cloud_devops", "data_ml", "mobile", "testing", "tools", "soft_skills"}

// skillCatalog maps category -> canonical skill -> extra aliases (the canonical
// name, lower-cased, is always an alias).
var skillCatalog = map[string]map[string][]string{
	"languages": {
		"JavaScript": {"js", "es6", "ecmascript"}, "TypeScript": {"ts"}, "Go": {"golang"}, "Python": {}, "Java": {},
		"C": {}, "C++": {"cpp"}, "C#": {"csharp"}, "Rust": {}, "Ruby": {}, "PHP": {}, "Kotlin": {}, "Swift": {},
		"Scala": {}, "Elixir": {}, "Dart": {}, "SQL": {}, "Bash": {"shell scripting", "shell"}, "R": {}, "HTML": {"html5"}, "CSS": {"css3"},
	},
	"frontend": {
		"React": {"react.js", "reactjs"}, "Next.js": {"nextjs", "next js"}, "Vue": {"vue.js", "vuejs"}, "Nuxt": {"nuxt.js"},
		"Angular": {"angularjs"}, "Svelte": {"sveltekit"}, "Redux": {"redux toolkit"}, "Tailwind CSS": {"tailwind", "tailwindcss"},
		"Sass": {"scss"}, "Webpack": {}, "Vite": {}, "React Query": {"tanstack query"}, "Zustand": {}, "GraphQL": {},
		"Three.js": {}, "Accessibility": {"a11y", "wcag"}, "Responsive Design": {"responsive web design"}, "Storybook": {},
		"Material UI": {"mui"}, "shadcn/ui": {"shadcn"}, "jQuery": {}, "Framer Motion": {},
	},
	"backend": {
		"Node.js": {"nodejs", "node js"}, "Express": {"express.js", "expressjs"}, "NestJS": {"nest.js"}, "Gin": {"gin-gonic"},
		"Django": {}, "Flask": {}, "FastAPI": {}, "Spring Boot": {"spring"}, "Rails": {"ruby on rails"}, "Laravel": {},
		".NET": {"asp.net", "dotnet", ".net core"}, "REST APIs": {"rest", "restful", "rest api", "restful apis"}, "gRPC": {},
		"Microservices": {"microservice"}, "WebSockets": {"websocket", "socket.io"}, "Kafka": {"apache kafka"},
		"RabbitMQ": {}, "OAuth": {"oauth2", "openid connect", "oidc"}, "JWT": {}, "System Design": {"distributed systems"},
	},
	"databases": {
		"PostgreSQL": {"postgres", "psql"}, "MySQL": {}, "MongoDB": {"mongo"}, "Redis": {}, "SQLite": {},
		"Elasticsearch": {"opensearch"}, "DynamoDB": {}, "Cassandra": {}, "Firebase": {"firestore"}, "Supabase": {},
		"Prisma": {}, "Microsoft SQL Server": {"sql server", "mssql"}, "Oracle": {},
	},
	"cloud_devops": {
		"AWS": {"amazon web services", "ec2", "s3", "lambda"}, "GCP": {"google cloud"}, "Azure": {}, "Docker": {},
		"Kubernetes": {"k8s"}, "Terraform": {}, "CI/CD": {"ci cd", "continuous integration"}, "GitHub Actions": {},
		"Jenkins": {}, "Linux": {"ubuntu"}, "Nginx": {}, "Vercel": {}, "Netlify": {}, "Helm": {}, "Ansible": {},
		"Prometheus": {}, "Grafana": {}, "Serverless": {},
	},
	"data_ml": {
		"Machine Learning": {"ml"}, "Deep Learning": {}, "TensorFlow": {}, "PyTorch": {}, "scikit-learn": {"sklearn"},
		"Pandas": {}, "NumPy": {}, "LLMs": {"llm", "large language models"}, "NLP": {"natural language processing"},
		"Data Analysis": {"data analytics"}, "Spark": {"apache spark", "pyspark"}, "Airflow": {}, "Tableau": {}, "Power BI": {},
		"ETL": {}, "LangChain": {},
	},
	"mobile": {
		"React Native": {}, "Flutter": {}, "Android": {}, "iOS": {}, "SwiftUI": {}, "Jetpack Compose": {}, "Expo": {},
	},
	"testing": {
		"Jest": {}, "Vitest": {}, "Cypress": {}, "Playwright": {}, "Selenium": {}, "Testing Library": {"react testing library"},
		"Unit Testing": {"unit tests"}, "TDD": {"test-driven development"}, "Pytest": {}, "JUnit": {},
	},
	"tools": {
		"Git": {}, "GitHub": {}, "GitLab": {}, "Jira": {}, "Figma": {}, "Postman": {}, "Agile": {"scrum", "kanban"},
		"Linux CLI": {}, "VS Code": {},
	},
	"soft_skills": {
		"Leadership": {"led a team", "team lead"}, "Mentoring": {"mentored", "mentorship"}, "Communication": {},
		"Collaboration": {"cross-functional"}, "Problem Solving": {"problem-solving"}, "Ownership": {},
	},
}

type skillMatcher struct {
	Name     string
	Category string
	re       *regexp.Regexp
}

var matchers = buildMatchers()

// Single-letter or ambiguous names that should only count in exact casing.
var caseSensitive = map[string]bool{"C": true, "R": true, "Go": true, "Gin": true, "Spring": true}

func buildMatchers() []skillMatcher {
	var out []skillMatcher
	for cat, skills := range skillCatalog {
		for name, aliases := range skills {
			terms := append([]string{name}, aliases...)
			var parts []string
			for _, t := range terms {
				parts = append(parts, regexp.QuoteMeta(t))
			}
			flags := "(?i)"
			if caseSensitive[name] {
				// Only the canonical casing, plus lower-case aliases (e.g. "golang").
				flags = ""
				for i, t := range terms {
					if i > 0 {
						parts[i] = "(?i:" + regexp.QuoteMeta(t) + ")"
					}
				}
			}
			pattern := flags + `(?:^|[^\pL\pN+#./])(?:` + strings.Join(parts, "|") + `)(?:$|[^\pL\pN+#/])`
			out = append(out, skillMatcher{Name: name, Category: cat, re: regexp.MustCompile(pattern)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FindSkills returns detected skills grouped by category, each list sorted.
func FindSkills(text string) map[string][]string {
	found := map[string][]string{}
	for _, m := range matchers {
		if m.Name == "Go" && !goContext(text) {
			continue
		}
		if m.re.MatchString(text) {
			found[m.Category] = append(found[m.Category], m.Name)
		}
	}
	return found
}

// SkillMentions counts how often each detected skill appears.
func SkillMentions(text string) map[string]int {
	out := map[string]int{}
	for _, m := range matchers {
		if m.Name == "Go" && !goContext(text) {
			continue
		}
		if n := len(m.re.FindAllStringIndex(text, -1)); n > 0 {
			out[m.Name] = n
		}
	}
	return out
}

// "Go" is a common English word; require a technical neighbour or "Golang".
var goTech = regexp.MustCompile(`(?i)golang|\bGo\b\s*(?:,|/|\(|lang|developer|engineer|backend|routines?|modules?)|(?:,|/)\s*Go\b`)

func goContext(text string) bool { return goTech.MatchString(text) }

// FlattenSkills returns every skill name from a grouped map.
func FlattenSkills(grouped map[string][]string) []string {
	var out []string
	for _, list := range grouped {
		out = append(out, list...)
	}
	sort.Strings(out)
	return out
}
