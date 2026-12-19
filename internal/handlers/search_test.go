package handlers

import "testing"

func TestTruncateKeepsRunes(t *testing.T) {
	if got := truncate("héllo wörld", 2); got != "h" {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("  short ", 50); got != "short" {
		t.Errorf("truncate = %q", got)
	}
	if dedupKey("Senior Go Engineer (Remote)", "ACME, Inc.") != dedupKey("senior go engineer remote", "acme inc") {
		t.Error("dedupKey should ignore case and punctuation")
	}
}
