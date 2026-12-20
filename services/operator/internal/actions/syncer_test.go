// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
	kubeherov1 "github.com/kubehero-io/platform/services/operator/api/v1"
	"github.com/kubehero-io/platform/services/operator/internal/controller"
)

const operatorNS = "kubehero-system"

var (
	k8s     client.Client
	counter atomic.Int64
)

func TestMain(m *testing.M) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		// Running from an IDE or plain `go test`: use the binaries
		// `make setup-envtest` left behind, if any.
		if entries, err := os.ReadDir(filepath.Join("..", "..", "bin", "k8s")); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					assets = filepath.Join("..", "..", "bin", "k8s", e.Name())
				}
			}
		}
	}
	if assets == "" {
		fmt.Println("envtest binaries not found (run `make test`); skipping the action channel suite")
		os.Exit(0)
	}
	if err := kubeherov1.AddToScheme(scheme.Scheme); err != nil {
		panic(err)
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
		BinaryAssetsDirectory: assets,
	}
	cfg, err := env.Start()
	if err != nil {
		panic(err)
	}
	k8s, err = client.New(cfg, client.Options{Scheme: scheme.Scheme})
	if err != nil {
		panic(err)
	}
	if err := k8s.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: operatorNS}}); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = env.Stop()
	os.Exit(code)
}

// ─── fakes ────────────────────────────────────────────────────────────

type report struct {
	id, state, msg string
	changeIDs      []string
}

type fakeAPI struct {
	mu       sync.Mutex
	actions  []*kuberov1.ClusterAction
	intents  []*kuberov1.ArmIntent
	syncErr  error
	lastSync *kuberov1.SyncClusterRequest
	reports  []report
}

func (f *fakeAPI) SyncCluster(_ context.Context, req *connect.Request[kuberov1.SyncClusterRequest]) (*connect.Response[kuberov1.SyncClusterResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.syncErr != nil {
		return nil, f.syncErr
	}
	f.lastSync = req.Msg
	return connect.NewResponse(&kuberov1.SyncClusterResponse{Actions: f.actions, ArmIntents: f.intents, PollSeconds: 30}), nil
}

func (f *fakeAPI) ReportAction(_ context.Context, req *connect.Request[kuberov1.ReportActionRequest]) (*connect.Response[kuberov1.ReportActionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports = append(f.reports, report{req.Msg.GetProposalId(), req.Msg.GetState(), req.Msg.GetMessage(), req.Msg.GetChangeIds()})
	// Mirror the control plane: the action's state follows the report.
	kept := f.actions[:0:0]
	for _, a := range f.actions {
		if a.GetProposalId() == req.Msg.GetProposalId() {
			if req.Msg.GetState() != "applying" {
				continue
			}
			a.State = "applying"
		}
		kept = append(kept, a)
	}
	f.actions = kept
	return connect.NewResponse(&kuberov1.ReportActionResponse{}), nil
}

func (f *fakeAPI) last(t *testing.T, id string) report {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.reports) - 1; i >= 0; i-- {
		if f.reports[i].id == id {
			return f.reports[i]
		}
	}
	t.Fatalf("no report for proposal %s (reports: %+v)", id, f.reports)
	return report{}
}

type fakeRecs struct {
	recs []*kuberov1.RightsizingRecommendation
}

func (f *fakeRecs) ListRightsizing(_ context.Context, req *kuberov1.ListRightsizingRequest) (*kuberov1.ListRightsizingResponse, error) {
	out := &kuberov1.ListRightsizingResponse{Source: "live"}
	for _, r := range f.recs {
		if r.GetNamespace() == req.GetNamespace() {
			out.Recommendations = append(out.Recommendations, r)
		}
	}
	return out, nil
}

func rec(ns, workload string, cpuCores float64, memBytes uint64, direction string) *kuberov1.RightsizingRecommendation {
	return &kuberov1.RightsizingRecommendation{
		Id: "t/" + ns + "/" + workload, Cluster: "c1", Namespace: ns, Workload: workload, WorkloadKind: "Deployment",
		Container: "app", Replicas: 2, CpuRecommendedCores: cpuCores, MemRecommendedBytes: memBytes, MemMaxBytes: memBytes,
		SavingsUsdMonth: 120, Confidence: "high", Direction: direction, Samples: 10000, Window: "7d",
	}
}

// ─── helpers ──────────────────────────────────────────────────────────

func newNamespace(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("shop-%d", counter.Add(1))
	if err := k8s.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}); err != nil {
		t.Fatal(err)
	}
	return name
}

func newID() string {
	return fmt.Sprintf("7c1f0a52-0000-4000-8000-%012d", counter.Add(1))
}

func deployment(t *testing.T, ns, name, cpu, mem string) {
	t.Helper()
	labels := map[string]string{"app": name}
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(int32(2)),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name: "app", Image: "registry.example/app:1",
					Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem),
					}},
				}}},
			},
		},
	}
	ctx := context.Background()
	if err := k8s.Create(ctx, d); err != nil {
		t.Fatal(err)
	}
	// envtest runs no deployment controller: mark the rollout settled.
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2, AvailableReplicas: 2}
	if err := k8s.Status().Update(ctx, d); err != nil {
		t.Fatal(err)
	}
}

func requests(t *testing.T, ns, name string) (cpu, mem string) {
	t.Helper()
	d := &appsv1.Deployment{}
	if err := k8s.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, d); err != nil {
		t.Fatal(err)
	}
	r := d.Spec.Template.Spec.Containers[0].Resources.Requests
	return r.Cpu().String(), r.Memory().String()
}

var testNow = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

type rig struct {
	api  *fakeAPI
	recs *fakeRecs
	sync *Syncer
	rec  *controller.RightsizingPolicyReconciler
}

func newRig() *rig {
	r := &rig{api: &fakeAPI{}, recs: &fakeRecs{}}
	r.sync = &Syncer{Client: k8s, API: r.api, ClusterID: "c1", Namespace: operatorNS, Now: time.Now}
	r.rec = &controller.RightsizingPolicyReconciler{
		Client: k8s, Scheme: k8s.Scheme(), Source: r.recs, ClusterID: "c1",
		ClusterLabels: controller.ParseClusterLabels("", "c1"), Now: func() time.Time { return testNow },
	}
	return r
}

func (r *rig) tick(t *testing.T) {
	t.Helper()
	if _, err := r.sync.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
}

func (r *rig) approve(ns, kind, workload string) string {
	id := newID()
	r.api.mu.Lock()
	r.api.actions = append(r.api.actions, &kuberov1.ClusterAction{
		ProposalId: id, Kind: "rightsizing.apply", Namespace: ns, WorkloadKind: kind, Workload: workload,
		ApprovedBy: "alice", ApprovedVia: "human", State: "approved",
	})
	r.api.mu.Unlock()
	return id
}

func policy(t *testing.T, id string) *kubeherov1.RightsizingPolicy {
	t.Helper()
	rp := &kubeherov1.RightsizingPolicy{}
	err := k8s.Get(context.Background(), client.ObjectKey{Namespace: operatorNS, Name: policyName(id)}, rp)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return rp
}

// reconcile runs the real RightsizingPolicy reconciler once, as the
// manager would on the policy's creation.
func (r *rig) reconcile(t *testing.T, id string) {
	t.Helper()
	_, err := r.rec.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: client.ObjectKey{Namespace: operatorNS, Name: policyName(id)},
	})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
}

// ─── tests ────────────────────────────────────────────────────────────

func TestApprovedProposalChangesOnlyItsWorkload(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	deployment(t, ns, "cart", "2", "4Gi")
	deployment(t, ns, "search", "2", "4Gi")
	// KubeHero would shrink both; only `cart` was proposed and approved.
	r.recs.recs = []*kuberov1.RightsizingRecommendation{
		rec(ns, "cart", 0.5, 1<<30, "downsize"),
		rec(ns, "search", 0.5, 1<<30, "downsize"),
	}
	id := r.approve(ns, "Deployment", "cart")

	r.tick(t)
	rp := policy(t, id)
	if rp == nil {
		t.Fatal("no policy was created for the approved proposal")
	}
	if rp.Annotations[controller.AnnotationArmed] != "true" || rp.Annotations[AnnotationApprovedBy] != "alice" ||
		rp.Annotations[AnnotationProposalID] != id || rp.Labels[LabelProposal] != id {
		t.Fatalf("provenance: labels=%v annotations=%v", rp.Labels, rp.Annotations)
	}
	if len(rp.Spec.Targets) != 1 || rp.Spec.Targets[0] != "Deployment/cart" || !rp.Spec.ReductionsOnly || rp.Spec.Mode != "apply" {
		t.Fatalf("spec: %+v", rp.Spec)
	}
	if got := r.api.last(t, id); got.state != "applying" {
		t.Fatalf("first report: %+v", got)
	}
	// The proposal's policy is not reported back as one of the cluster's policies.
	for _, p := range r.api.lastSync.GetPolicies() {
		if strings.HasPrefix(p.GetName(), policyPrefix) {
			t.Fatalf("proposal policy leaked into the mirror: %s", p.GetName())
		}
	}

	// A second pass before the reconciler ran changes nothing.
	r.tick(t)
	if cpu, _ := requests(t, ns, "cart"); cpu != "2" {
		t.Fatalf("the syncer itself must never patch a workload; cart cpu = %s", cpu)
	}

	r.reconcile(t, id)
	// The reconciler's own guards hold: at most a 50% step per change.
	if cpu, mem := requests(t, ns, "cart"); cpu != "1" || mem != "2Gi" {
		t.Fatalf("cart after apply: cpu=%s mem=%s", cpu, mem)
	}
	if cpu, mem := requests(t, ns, "search"); cpu != "2" || mem != "4Gi" {
		t.Fatalf("search was not proposed and must be untouched: cpu=%s mem=%s", cpu, mem)
	}

	r.tick(t)
	got := r.api.last(t, id)
	if got.state != "applied" || len(got.changeIDs) != 1 || !strings.Contains(got.msg, "cpu 2 to 1") || !strings.Contains(got.msg, "kubehero undo "+got.changeIDs[0]) {
		t.Fatalf("final report: %+v", got)
	}
	if policy(t, id) != nil {
		t.Fatal("the policy must be removed once the outcome is reported")
	}
	// Nothing further happens on later passes.
	before := len(r.api.reports)
	r.tick(t)
	if len(r.api.reports) != before {
		t.Fatalf("unexpected extra reports: %+v", r.api.reports[before:])
	}
}

func TestProposalNeverRaisesRequests(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	deployment(t, ns, "api", "500m", "1Gi")
	// Usage grew between approval and apply: KubeHero now wants more.
	r.recs.recs = []*kuberov1.RightsizingRecommendation{rec(ns, "api", 2, 4<<30, "upsize")}
	id := r.approve(ns, "Deployment", "api")
	r.tick(t)
	r.reconcile(t, id)
	if cpu, mem := requests(t, ns, "api"); cpu != "500m" || mem != "1Gi" {
		t.Fatalf("a proposal raised requests: cpu=%s mem=%s", cpu, mem)
	}
	r.tick(t)
	got := r.api.last(t, id)
	if got.state != "failed" || !strings.Contains(got.msg, "only reduces") {
		t.Fatalf("report: %+v", got)
	}
	if policy(t, id) != nil {
		t.Fatal("policy should be removed after a failed proposal")
	}
}

func TestRefusedBeforeAnythingIsCreated(t *testing.T) {
	cases := []struct {
		name   string
		action func(ns string) *kuberov1.ClusterAction
		want   string
	}{
		{"protected namespace", func(string) *kuberov1.ClusterAction {
			return &kuberov1.ClusterAction{Kind: "rightsizing.apply", Namespace: "kube-system", WorkloadKind: "Deployment", Workload: "coredns"}
		}, "protected"},
		{"the operator's own namespace", func(string) *kuberov1.ClusterAction {
			return &kuberov1.ClusterAction{Kind: "rightsizing.apply", Namespace: operatorNS, WorkloadKind: "Deployment", Workload: "kubehero-operator"}
		}, "protected"},
		{"unknown action kind", func(ns string) *kuberov1.ClusterAction {
			return &kuberov1.ClusterAction{Kind: "workload.delete", Namespace: ns, WorkloadKind: "Deployment", Workload: "cart"}
		}, "does not apply"},
		{"unsupported workload kind", func(ns string) *kuberov1.ClusterAction {
			return &kuberov1.ClusterAction{Kind: "rightsizing.apply", Namespace: ns, WorkloadKind: "DaemonSet", Workload: "agent"}
		}, "not supported"},
		{"name that is not a name", func(ns string) *kuberov1.ClusterAction {
			return &kuberov1.ClusterAction{Kind: "rightsizing.apply", Namespace: ns, WorkloadKind: "Deployment", Workload: "cart,Deployment/search"}
		}, "not valid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig()
			ns := newNamespace(t)
			a := tc.action(ns)
			a.ProposalId, a.State, a.ApprovedBy = newID(), "approved", "alice"
			r.api.actions = []*kuberov1.ClusterAction{a}
			r.tick(t)
			got := r.api.last(t, a.GetProposalId())
			if got.state != "failed" || !strings.Contains(got.msg, tc.want) {
				t.Fatalf("report: %+v", got)
			}
			if policy(t, a.GetProposalId()) != nil {
				t.Fatal("a policy was created for a refused action")
			}
		})
	}
}

func TestMissingWorkloadFails(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	id := r.approve(ns, "Deployment", "ghost")
	r.tick(t)
	r.reconcile(t, id)
	r.tick(t)
	if got := r.api.last(t, id); got.state != "failed" || !strings.Contains(got.msg, "not found") {
		t.Fatalf("report: %+v", got)
	}
}

func TestWithdrawnProposalPolicyIsRemoved(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	deployment(t, ns, "cart", "2", "4Gi")
	id := r.approve(ns, "Deployment", "cart")
	r.tick(t)
	if policy(t, id) == nil {
		t.Fatal("policy not created")
	}
	// Withdrawn, timed out, or the feature was switched off: the
	// control plane stops listing it.
	r.api.actions = nil
	r.tick(t)
	if policy(t, id) != nil {
		t.Fatal("a policy the control plane no longer approves must be removed")
	}
	if cpu, _ := requests(t, ns, "cart"); cpu != "2" {
		t.Fatalf("cart changed: %s", cpu)
	}
}

func TestControlPlaneDownStartsNothing(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	deployment(t, ns, "cart", "2", "4Gi")
	id := r.approve(ns, "Deployment", "cart")
	r.api.syncErr = errors.New("connection refused")
	if _, err := r.sync.Tick(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	if policy(t, id) != nil {
		t.Fatal("a policy was created without word from the control plane")
	}
}

func TestPolicyRemovedMidFlightIsReported(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	deployment(t, ns, "cart", "2", "4Gi")
	id := r.approve(ns, "Deployment", "cart")
	r.tick(t)
	if err := k8s.Delete(context.Background(), policy(t, id)); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	if got := r.api.last(t, id); got.state != "failed" || !strings.Contains(got.msg, "removed") {
		t.Fatalf("report: %+v", got)
	}
	if policy(t, id) != nil {
		t.Fatal("the policy must not be recreated")
	}
}

func TestTamperedPolicyIsNotTrusted(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	deployment(t, ns, "cart", "2", "4Gi")
	id := r.approve(ns, "Deployment", "cart")
	r.tick(t)
	rp := policy(t, id)
	rp.Spec.Targets = nil // widened to the whole namespace
	if err := k8s.Update(context.Background(), rp); err != nil {
		t.Fatal(err)
	}
	// The reconciler refuses a proposal policy that is not confined…
	r.reconcile(t, id)
	got := policy(t, id)
	ready := meta.FindStatusCondition(got.Status.Conditions, controller.ConditionReady)
	if ready == nil || ready.Status != metav1.ConditionFalse {
		t.Fatalf("Ready condition: %+v", ready)
	}
	if cpu, _ := requests(t, ns, "cart"); cpu != "2" {
		t.Fatalf("a widened proposal policy changed a workload: %s", cpu)
	}
	// …and the syncer reports it and removes it.
	r.tick(t)
	if rep := r.api.last(t, id); rep.state != "failed" || !strings.Contains(rep.msg, "does not match") {
		t.Fatalf("report: %+v", rep)
	}
	if policy(t, id) != nil {
		t.Fatal("tampered policy should be removed")
	}
}

func TestArmRequestsAndPolicyMirror(t *testing.T) {
	r := newRig()
	ns := newNamespace(t)
	ctx := context.Background()
	rp := &kubeherov1.RightsizingPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "shrink"},
		Spec: kubeherov1.RightsizingPolicySpec{Mode: "apply", Scope: kubeherov1.Scope{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"team": "shop"}},
		}},
	}
	if err := k8s.Create(ctx, rp); err != nil {
		t.Fatal(err)
	}
	find := func() *kuberov1.ObservedPolicy {
		for _, p := range r.api.lastSync.GetPolicies() {
			if p.GetNamespace() == ns && p.GetName() == "shrink" {
				return p
			}
		}
		return nil
	}
	r.tick(t)
	got := find()
	if got == nil || got.GetKind() != "RightsizingPolicy" || got.GetArmed() || !strings.Contains(got.GetSpecJson(), `"mode":"apply"`) || got.GetGeneration() != 1 {
		t.Fatalf("observed: %+v", got)
	}
	if r.api.lastSync.GetClusterId() != "c1" {
		t.Fatalf("cluster id: %q", r.api.lastSync.GetClusterId())
	}

	// An admin arms it in the dashboard.
	r.api.intents = []*kuberov1.ArmIntent{{Kind: "RightsizingPolicy", Namespace: ns, Name: "shrink", Armed: true, Actor: "alice"}}
	r.tick(t)
	if err := k8s.Get(ctx, client.ObjectKeyFromObject(rp), rp); err != nil {
		t.Fatal(err)
	}
	if rp.Annotations[controller.AnnotationArmed] != "true" || rp.Annotations[AnnotationArmedBy] != "alice" {
		t.Fatalf("annotations: %v", rp.Annotations)
	}
	if !controller.IsArmed(rp, nil) {
		t.Fatal("the reconciler should now see the policy as armed")
	}
	r.tick(t)
	if !find().GetArmed() {
		t.Fatal("the next sync should report it armed")
	}

	// And disarms it.
	r.api.intents = []*kuberov1.ArmIntent{{Kind: "RightsizingPolicy", Namespace: ns, Name: "shrink", Armed: false, Actor: "bob"}}
	r.tick(t)
	_ = k8s.Get(ctx, client.ObjectKeyFromObject(rp), rp)
	if controller.IsArmed(rp, nil) || rp.Annotations[AnnotationArmedBy] != "bob" {
		t.Fatalf("after disarm: %v", rp.Annotations)
	}

	// Requests for unknown kinds or vanished policies are ignored.
	r.api.intents = []*kuberov1.ArmIntent{
		{Kind: "Deployment", Namespace: ns, Name: "cart", Armed: true},
		{Kind: "BudgetPolicy", Namespace: ns, Name: "gone", Armed: true},
	}
	r.tick(t)
}
