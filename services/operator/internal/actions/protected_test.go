package actions

import "testing"

func TestProtectedFailsClosedOnAMalformedPattern(t *testing.T) {
	s := &Syncer{Namespace: "kubehero-system", Protected: []string{"kube-system", "payments-*"}}
	for ns, want := range map[string]bool{"kubehero-system": true, "kube-system": true, "payments-eu": true, "shop": false} {
		if got := s.protected(ns); got != want {
			t.Errorf("protected(%q) = %v, want %v", ns, got, want)
		}
	}
	s.Protected = []string{"payments-["}
	if !s.protected("shop") {
		t.Error("a malformed pattern must protect every namespace")
	}
	if bad := BadPatterns([]string{"kube-system", "payments-[", "ok-*"}); len(bad) != 1 || bad[0] != "payments-[" {
		t.Errorf("BadPatterns: %v", bad)
	}
}
