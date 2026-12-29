package repair

import (
	"strings"
	"testing"
)

func TestORCIDAuthorSurnameGuard(t *testing.T) {
	// PDF text layer has ORCID icon "iD" concatenated onto author surnames
	orig := "Authors: Alex Alderid, Taylor Bramid, Jordan Corvoid. The flu fluid effect is diferent."
	md := "Authors: Alex Alder, Taylor Bram, Jordan Corvo. The flu fluid efect is diferent."
	res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	for _, bad := range []string{"Alderid", "Bramid", "Corvoid"} {
		if strings.Contains(res.Text, bad) {
			t.Errorf("ORCID contamination %q leaked into calibrated text: %s", bad, res.Text)
		}
	}
	for _, keep := range []string{"Alder", "Bram", "Corvo"} {
		if !strings.Contains(res.Text, keep) {
			t.Errorf("author surname %q was altered: %s", keep, res.Text)
		}
	}
	// Normal ligature repair must still work
	if !strings.Contains(res.Text, "effect") {
		t.Errorf("normal ligature fix efect->effect broken: %s", res.Text)
	}
}
