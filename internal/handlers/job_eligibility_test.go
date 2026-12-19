package handlers

import "testing"

func TestMinimumINRAnnualSalary(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want float64
		ok   bool
	}{
		{name: "rupee lakh range", in: "INR 4-6 LPA", want: 400000, ok: true},
		{name: "monthly rupee range", in: "INR 40,000-60,000 per month", want: 480000, ok: true},
		{name: "lakh range without currency prefix", in: "3-5 lakhs", want: 300000, ok: true},
		{name: "unknown currency", in: "USD 50,000", ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := minimumINRAnnualSalary(tt.in)
			if ok != tt.ok || got != tt.want {
				t.Errorf("minimumINRAnnualSalary(%q) = (%v, %v), want (%v, %v)", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestRequiredExperienceYearsUsesUpperBound(t *testing.T) {
	tests := []struct {
		text string
		want float64
	}{
		{text: "0-2 years experience", want: 2},
		{text: "1 to 3 years experience", want: 3},
		{text: "1+ years experience", want: 99},
		{text: "1 year experience", want: 1},
		{text: "Fresher role", want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			if got := requiredExperienceYears(tt.text); got != tt.want {
				t.Errorf("requiredExperienceYears(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

func TestMeetsJobCriteriaRejectsExperienceAboveOneYear(t *testing.T) {
	for _, jobText := range []string{"0-2 years experience", "1+ years experience"} {
		if meetsJobCriteria("India", "4 LPA", "jobs@example.com", jobText, 80, 60) {
			t.Errorf("meetsJobCriteria accepted %q", jobText)
		}
	}
	if !meetsJobCriteria("India", "4 LPA", "jobs@example.com", "Fresher role", 80, 60) {
		t.Error("meetsJobCriteria rejected a role meeting all criteria")
	}
}
