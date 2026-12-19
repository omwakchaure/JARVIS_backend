package handlers

import (
	"regexp"
	"strconv"
	"strings"
)

var inrSalaryRE = regexp.MustCompile(`(?i)(\x{20B9}|INR\s*)\s*([0-9][0-9,.]*)(?:\s*(?:-|to)\s*[0-9][0-9,.]*)?\s*(lpa|lakhs?|l|m|k)?`)
var lpaSalaryRE = regexp.MustCompile(`(?i)([0-9][0-9,.]*)\s*(-\s*[0-9][0-9,.]*)?\s*(lpa|lakhs?|l)\b`)
var experienceRE = regexp.MustCompile(`(?i)([0-9]+(\.[0-9]+)?)\s*(\+|to|-)?\s*([0-9]+(\.[0-9]+)?)?\s*(years?|yrs?)\b`)

// meetsJobCriteria applies the user's initial India-wide, 4 LPA, one-year,
// contact-email criteria. Unknown salary or experience is excluded so the
// surfaced list only contains postings that can be checked against the rules.
func meetsJobCriteria(location, salary, email, jobText string, skillScore, minSkillScore int) bool {
	if skillScore < minSkillScore || strings.TrimSpace(email) == "" {
		return false
	}
	loc := strings.ToLower(location)
	indiaPlaces := []string{"india", "bengaluru", "bangalore", "pune", "hyderabad", "mumbai", "delhi", "new delhi",
		"chennai", "kolkata", "gurugram", "gurgaon", "noida", "ahmedabad", "jaipur", "indore", "kochi", "coimbatore", "lucknow"}
	inIndia := strings.Contains(loc, "remote")
	for _, place := range indiaPlaces {
		if strings.Contains(loc, place) {
			inIndia = true
			break
		}
	}
	if !inIndia {
		return false
	}
	annual, ok := minimumINRAnnualSalary(salary)
	if !ok || annual < 400000 {
		return false
	}
	return requiredExperienceYears(jobText) <= 1
}

func minimumINRAnnualSalary(s string) (float64, bool) {
	lower := strings.ToLower(s)
	if !strings.Contains(lower, "inr") && !strings.Contains(s, "\u20B9") {
		m := lpaSalaryRE.FindStringSubmatch(s)
		if len(m) < 4 {
			return 0, false
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
		return n * 100000, err == nil
	}
	m := inrSalaryRE.FindStringSubmatch(s)
	if len(m) < 4 {
		return 0, false
	}
	n, err := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", ""), 64)
	if err != nil {
		return 0, false
	}
	switch strings.ToLower(m[3]) {
	case "lpa", "lakh", "lakhs", "l":
		n *= 100000
	case "m":
		n *= 1000000
	case "k":
		n *= 1000
	}
	if strings.Contains(lower, "/ month") || strings.Contains(lower, "per month") || strings.Contains(lower, "monthly") {
		n *= 12
	}
	return n, true
}

func requiredExperienceYears(text string) float64 {
	m := experienceRE.FindStringSubmatch(text)
	if len(m) > 1 {
		if m[3] == "+" {
			return 99
		}
		if m[4] != "" {
			n, err := strconv.ParseFloat(m[4], 64)
			if err == nil {
				return n
			}
		}
		n, err := strconv.ParseFloat(m[1], 64)
		if err == nil {
			return n
		}
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "fresher") || strings.Contains(lower, "entry-level") || strings.Contains(lower, "entry level") ||
		strings.Contains(lower, "new graduate") || strings.Contains(lower, "junior") {
		return 0
	}
	return 99
}
