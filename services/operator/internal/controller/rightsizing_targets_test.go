// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package controller

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
	kubeherov1 "github.com/kubehero-io/platform/services/operator/api/v1"
)

func TestTargets(t *testing.T) {
	for _, tc := range []struct {
		targets    []string
		kind, name string
		want       bool
	}{
		{nil, "Deployment", "cart", true},
		{[]string{"Deployment/cart"}, "Deployment", "cart", true},
		{[]string{"deployment/cart"}, "Deployment", "cart", true},
		{[]string{"Deployment/cart"}, "StatefulSet", "cart", false},
		{[]string{"Deployment/cart"}, "Deployment", "cart-v2", false},
		{[]string{"cart"}, "StatefulSet", "cart", true},
		{[]string{"search", " Deployment/cart "}, "Deployment", "cart", true},
		{[]string{"search"}, "Deployment", "cart", false},
		// Globs and prefixes are not a thing: a target is one workload.
		{[]string{"*"}, "Deployment", "cart", false},
		{[]string{"Deployment/*"}, "Deployment", "cart", false},
		{[]string{"car"}, "Deployment", "cart", false},
	} {
		if got := targeted(tc.targets, tc.kind, tc.name); got != tc.want {
			t.Errorf("targeted(%v, %s, %s) = %v, want %v", tc.targets, tc.kind, tc.name, got, tc.want)
		}
	}
	ws := []workload{{Kind: "Deployment", Name: "cart"}, {Kind: "Deployment", Name: "search"}, {Kind: "StatefulSet", Name: "cart"}}
	if got := filterTargets(ws, []string{"Deployment/cart"}); len(got) != 1 || got[0].Kind != "Deployment" || got[0].Name != "cart" {
		t.Fatalf("filterTargets: %+v", got)
	}
	if got := filterTargets(ws, nil); len(got) != 3 {
		t.Fatalf("no targets keeps everything: %d", len(got))
	}
}

func TestReductionsOnly(t *testing.T) {
	w := workload{Kind: "Deployment", Namespace: "ns", Name: "api", Replicas: 2}
	p := planParams{Mode: kubeherov1.RightsizingModeApply, Armed: true, ClusterKnown: true,
		MinConfidence: "medium", MinReplicas: 1, MaxChangePerDay: 1, ReductionsOnly: true}
	plan := func(c corev1.Container, rec *kuberov1.RightsizingRecommendation, params planParams) *containerPlan {
		w := w
		w.Containers = []corev1.Container{c}
		wp := planWorkload(w, map[string]*kuberov1.RightsizingRecommendation{"app": rec}, autoscalerInfo{}, nil, params)
		if wp == nil {
			return nil
		}
		return wp.Containers[0]
	}

	// Both down: untouched by the flag.
	cp := plan(testContainer("2", "4Gi", "", ""), testRec(1, 2*gi, 2*gi), p)
	if cp == nil || !cp.OK || cp.Change.CPURequest == nil || cp.Change.MemoryRequest == nil {
		t.Fatalf("reductions should pass: %+v", cp)
	}

	// CPU down, memory up: the reduction goes ahead, the raise is dropped.
	cp = plan(testContainer("2", "1Gi", "", ""), testRec(1, 2*gi, 2*gi), p)
	if cp == nil || !cp.OK {
		t.Fatalf("mixed plan should still apply its reduction: %+v", cp)
	}
	if _, raised := cp.Requests[corev1.ResourceMemory]; raised || cp.Change.MemoryRequest != nil {
		t.Fatalf("memory raise survived: %+v", cp.Requests)
	}
	if q := cp.Requests[corev1.ResourceCPU]; q.String() != "1" {
		t.Fatalf("cpu reduction lost: %v", cp.Requests)
	}
	if !strings.Contains(cp.Change.Reason, "memory increase skipped") {
		t.Fatalf("reason: %q", cp.Change.Reason)
	}

	// Everything up: blocked, nothing to patch.
	up := testRec(4, 8*gi, 8*gi)
	up.Direction, up.SavingsUsdMonth = "upsize", -50
	cp = plan(testContainer("1", "1Gi", "", ""), up, p)
	if cp == nil || cp.OK || cp.Change.Outcome != kubeherov1.ChangeOutcomeBlocked || len(cp.Requests) != 0 {
		t.Fatalf("an all-raise plan must be blocked: %+v", cp)
	}
	if cp.Change.SavingsUSDMonth != money(0) {
		t.Fatalf("savings of a blocked raise: %s", cp.Change.SavingsUSDMonth)
	}
	// With limits scaled too, the limit raise is dropped with the request.
	withLimits := p
	withLimits.AdjustLimits = true
	cp = plan(testContainer("1", "1Gi", "2", "2Gi"), up, withLimits)
	if cp == nil || len(cp.Limits) != 0 || cp.Change.CPULimit != nil || cp.Change.MemoryLimit != nil {
		t.Fatalf("limit raises survived: %+v", cp)
	}

	// Without the flag the same recommendation raises as before.
	p.ReductionsOnly = false
	cp = plan(testContainer("1", "1Gi", "", ""), up, p)
	if cp == nil || !cp.OK || len(cp.Requests) != 2 {
		t.Fatalf("default behaviour changed: %+v", cp)
	}
}

func TestProposalPolicyMustBeConfined(t *testing.T) {
	mk := func(label bool, targets []string, reductions bool) *kubeherov1.RightsizingPolicy {
		rp := &kubeherov1.RightsizingPolicy{Spec: kubeherov1.RightsizingPolicySpec{
			Mode: kubeherov1.RightsizingModeApply, Targets: targets, ReductionsOnly: reductions,
			Scope: kubeherov1.Scope{NamespaceSelector: &metav1.LabelSelector{}},
		}}
		if label {
			rp.Labels = map[string]string{LabelProposal: "7c1f0a52-0000-4000-8000-000000000001"}
		}
		return rp
	}
	if _, err := resolveSpec(mk(true, []string{"Deployment/cart"}, true)); err != nil {
		t.Fatalf("a confined proposal policy is valid: %v", err)
	}
	// What an out-of-date CRD leaves behind after pruning the new fields.
	for name, rp := range map[string]*kubeherov1.RightsizingPolicy{
		"no targets":         mk(true, nil, true),
		"two targets":        mk(true, []string{"Deployment/cart", "Deployment/search"}, true),
		"may raise requests": mk(true, []string{"Deployment/cart"}, false),
		"both pruned":        mk(true, nil, false),
	} {
		if _, err := resolveSpec(rp); err == nil || !strings.Contains(err.Error(), "proposal policy") {
			t.Errorf("%s: want a refusal, got %v", name, err)
		}
	}
	// Ordinary policies are unaffected.
	if _, err := resolveSpec(mk(false, nil, false)); err != nil {
		t.Fatalf("ordinary policy: %v", err)
	}
	if _, err := resolveSpec(mk(false, []string{"a/b/c"}, false)); err == nil {
		t.Fatal("a malformed target should be rejected")
	}
}
