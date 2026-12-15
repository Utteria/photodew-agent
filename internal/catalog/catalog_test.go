// SPDX-License-Identifier: MIT
package catalog

import "testing"

func TestPickInstallWeightsAndSafeID(t *testing.T) {
	got := pickInstallWeights([]int{300, 400, 500, 700})
	if len(got) != 2 || got[0] != 400 || got[1] != 700 {
		t.Fatalf("expected [400 700], got %v", got)
	}
	if safeIDPattern.MatchString("../evil") {
		t.Fatal("path traversal id must be rejected")
	}
	if !safeIDPattern.MatchString("noto-sans-sc") {
		t.Fatal("valid font id rejected")
	}
}
