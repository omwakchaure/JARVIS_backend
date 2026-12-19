// Package jobfit decides whether a job is realistic for a resume (role, seniority,
// location, freshness) and how well it fits.
package jobfit

import (
	"regexp"
	"strconv"
	"strings"
)

// Role is the job family a title belongs to.
type Role string

const (
	RoleFullStack Role = "full_stack"
	RoleFrontend  Role = "frontend"
	RoleBackend   Role = "backend"
	RoleSoftware  Role = "software" // generic "Software Engineer"
	RoleMobile    Role = "mobile"
	RoleData      Role = "data"
	RoleDevOps    Role = "devops"
	RoleTech      Role = "tech"  // other engineering (QA, security, embedded…)
	RoleOther     Role = "other" // not a software role
)

var (
	titleSplitRe = regexp.MustCompile(`\s[-–—|]\s|[,(\[|]`)
	// Checked against the leading part of the title only, so "Software Engineer, Sales Tools" survives.
	notDevRe = regexp.MustCompile(`(?i)\b(analyst|advocate|evangelist|manager|director|vp|vice president|chief|cto|ceo|sales|pre-?sales|account(?:ant|ing)?|partner|recruit\w*|marketing|business develop\w*|trainer|mentor|tutor|designer|writer|solutions? (?:engineer|architect|consultant)|support|customer|administrator|consultant|mechanical|electrical|civil|fpga|hardware|process|network|interpreter|translat\w*|supply|legal|coordinator)\b`)

	mobileRe    = regexp.MustCompile(`(?i)\b(react native|flutter|android|ios|mobile)\b`)
	dataRe      = regexp.MustCompile(`(?i)\b(data (?:engineer|engineering|scientist|science)|ai engineer|machine learning|ml engineer|ai/ml|deep learning)\b`)
	devopsRe    = regexp.MustCompile(`(?i)\b(dev ?ops|sre|site reliability|platform engineer|cloud engineer|infrastructure)\b`)
	techRe      = regexp.MustCompile(`(?i)\b(qa|quality assurance|test(?:er|ing)?|sdet|automation|security|embedded|firmware|kernel|unity|unreal|game|blockchain|web3|salesforce|sap|wordpress|zoho|shopify|odoo|servicenow)\b`)
	fullStackRe = regexp.MustCompile(`(?i)full[\s-]?stack|\b(mern|mean|pern)\b`)
	frontendRe  = regexp.MustCompile(`(?i)front[\s-]?end|\bfe\b|\bui (?:engineer|developer)|\b(react|reactjs|angular|vue|next\.?js)\b`)
	backendRe   = regexp.MustCompile(`(?i)back[\s-]?end|\b(node|node\.?js|golang|go|java|python|django|rails|ruby|php|laravel|\.net|c#|spring)\b.*\b(developer|engineer|dev)\b|\bapi (?:engineer|developer)`)
	softwareRe  = regexp.MustCompile(`(?i)\b(software|sde|developer|programmer|web|application engineer|product engineer)\b`)
	engineerRe  = regexp.MustCompile(`(?i)\b(engineer|engineering|intern|trainee|tech)\b`)
)

// ClassifyTitle returns the job family for a title.
func ClassifyTitle(title string) Role {
	head := title
	if loc := titleSplitRe.FindStringIndex(title); loc != nil && loc[0] > 3 {
		head = title[:loc[0]]
	}
	if notDevRe.MatchString(head) {
		return RoleOther
	}
	switch {
	case mobileRe.MatchString(head):
		return RoleMobile
	case techRe.MatchString(title):
		return RoleTech
	case dataRe.MatchString(head) && !fullStackRe.MatchString(head):
		return RoleData
	case fullStackRe.MatchString(title):
		return RoleFullStack
	case dataRe.MatchString(title):
		return RoleData
	case devopsRe.MatchString(head):
		return RoleDevOps
	case frontendRe.MatchString(title):
		return RoleFrontend
	case backendRe.MatchString(title):
		return RoleBackend
	case softwareRe.MatchString(title):
		return RoleSoftware
	case engineerRe.MatchString(title):
		return RoleTech
	}
	return RoleOther
}

// ---------------------------------------------------------------- seniority

var (
	seniorRe     = regexp.MustCompile(`(?i)\b(senior|sr|lead|staff|principal|architect|head|iii|iv)\b`)
	seniorDescRe = regexp.MustCompile(`(?i)\b(?:looking for|seeking|hiring|need)\s+(?:an?\s+)?(?:experienced\s+)?(?:senior|lead|principal|staff)\b`)
	entryRe      = regexp.MustCompile(`(?i)\b(junior|jr|intern|internship|trainee|associate|graduate|fresher|freshers|entry[\s-]level|new grad|all levels|sde[\s-]?(?:1|i)|engineer (?:1|i))\b`)
	campusRe     = regexp.MustCompile(`\b(?:IIT|NIT|IIIT|BITS)\b|(?i)\b(?:on-?campus|campus hiring|20\d\d intern)`)
	internRe     = regexp.MustCompile(`(?i)\b(intern|internship)\b`)
	yearsRe      = regexp.MustCompile(`(?i)(\d{1,2})(?:\.\d+)?\s*(?:\+|plus)?\s*(?:(?:-|–|—|to)\s*\d{1,2}(?:\.\d+)?\s*\+?)?\s*(?:years?|yrs?)\b`)
	expCtxRe     = regexp.MustCompile(`(?i)experience|\bexp\b|professional|hands-on|track record`)
	notExpRe     = regexp.MustCompile(`(?i)\b(ago|old|history|anniversary|founded|contract|warranty)\b`)
)

func IsSenior(title string) bool { return seniorRe.MatchString(title) && !entryRe.MatchString(title) }
func IsEntry(title string) bool  { return entryRe.MatchString(title) }

// IsCampusOnly spots postings for current students of particular colleges.
func IsCampusOnly(title string) bool { return campusRe.MatchString(title) }
func IsIntern(title string) bool     { return internRe.MatchString(title) }

// RequiredYears returns the minimum experience a posting asks for; ok is false when it doesn't say.
// When several are listed ("5+ years… 2+ years of React") the highest lower bound wins.
func RequiredYears(text string) (years float64, ok bool) {
	for _, m := range yearsRe.FindAllStringSubmatchIndex(text, -1) {
		n, err := strconv.Atoi(text[m[2]:m[3]])
		if err != nil || n > 15 { // "25 years of history"
			continue
		}
		from, to := max(0, m[0]-50), min(len(text), m[1]+70)
		if !expCtxRe.MatchString(text[from:to]) || notExpRe.MatchString(text[m[1]:min(len(text), m[1]+15)]) {
			continue
		}
		if !ok || float64(n) > years {
			years, ok = float64(n), true
		}
	}
	return years, ok
}

// ---------------------------------------------------------------- location

// Reach says whether someone in India can take the job.
type Reach string

const (
	ReachIndia     Reach = "india"
	ReachWorldwide Reach = "worldwide"
	ReachUnclear   Reach = "unclear"
	ReachElsewhere Reach = "elsewhere"
)

var (
	indiaRe     = regexp.MustCompile(`(?i)\b(india|bengaluru|bangalore|pune|hyderabad|mumbai|navi mumbai|thane|delhi|chennai|kolkata|gurugram|gurgaon|noida|ahmedabad|jaipur|indore|kochi|coimbatore|lucknow|nagpur|nashik|chandigarh|mohali|thiruvananthapuram|trivandrum|vadodara|surat|bhubaneswar)\b`)
	worldwideRe = regexp.MustCompile(`(?i)\b(worldwide|anywhere|global|apac|asia)\b`)
	moreRe      = regexp.MustCompile(`\+\d+ more`)
)

// IndiaPattern is the place list as a Postgres regular expression.
func IndiaPattern() string {
	return strings.NewReplacer(`(?i)`, "", `\b`, `\y`).Replace(indiaRe.String())
}

// IsIndia reports whether text names India or a major Indian city.
func IsIndia(text string) bool { return indiaRe.MatchString(text) }

// manyCountries is true for "India, Algeria, Angola +104 more" but not for a list of Indian cities.
func manyCountries(loc string) bool {
	others := 0
	for _, part := range strings.Split(strings.TrimSuffix(loc, " (Remote)"), ",") {
		if !indiaRe.MatchString(part) {
			others++
		}
	}
	return others > 3 || others > 0 && moreRe.MatchString(loc)
}

// ClassifyLocation works out whether a job is open to someone in India.
func ClassifyLocation(location, salary string) Reach {
	loc := strings.TrimSpace(location)
	bare := strings.Trim(strings.NewReplacer("(remote)", "", "remote", "").Replace(strings.ToLower(loc)), " ,-()")
	switch {
	case indiaRe.MatchString(loc):
		if manyCountries(loc) {
			return ReachWorldwide // India is just one of a long list
		}
		return ReachIndia
	case worldwideRe.MatchString(loc), loc != "" && bare == "":
		return ReachWorldwide
	case strings.Contains(strings.ToUpper(salary), "INR") || strings.Contains(salary, "₹"):
		return ReachIndia // paid in rupees, whatever the location field says
	case loc == "", moreRe.MatchString(loc):
		return ReachUnclear
	}
	return ReachElsewhere
}
