// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

// Package proposals is the gate between agents and the cluster. An
// agent (or a person) files a proposal for one bounded change; an
// admin approves or rejects it; approved cluster changes are handed to
// that cluster's operator, which is the only component that writes to
// workloads. Nothing in this package talks to Kubernetes.
package proposals

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

// Kinds a proposal may have. The list is a whitelist: anything else is
// refused before it is stored.
const (
	KindRightsizingApply = "rightsizing.apply"
	KindAlertRuleUpsert  = "alert_rule.upsert"
	KindSilenceCreate    = "silence.create"
)

// States.
const (
	StateProposed  = "proposed"
	StateApproved  = "approved"
	StateApplying  = "applying"
	StateApplied   = "applied"
	StateFailed    = "failed"
	StateRejected  = "rejected"
	StateWithdrawn = "withdrawn"
	StateExpired   = "expired"
)

const (
	// TTL is how long an undecided proposal stays open. A week-old
	// recommendation is stale, so it expires instead of being applied.
	TTL = 7 * 24 * time.Hour
	// ApplyTimeout is how long an approved cluster change may wait for
	// the operator before it is marked failed.
	ApplyTimeout = 2 * time.Hour
	// MaxSilence bounds an agent-proposed silence.
	MaxSilence = 24 * time.Hour

	maxRationale = 4000
	maxEvidence  = 20
	maxParams    = 16 << 10
)

var (
	ErrNotFound = errors.New("proposal not found")
	// ErrState means the proposal is not in a state that allows the
	// transition (already decided, expired, …).
	ErrState = errors.New("proposal is not in a state that allows this")
)

// Evidence points the reviewer at a signal KubeHero holds.
type Evidence struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
	Note string `json:"note,omitempty"`
}

// Change is one container's resource change, as KubeHero measured it.
type Change struct {
	Container       string  `json:"container"`
	CPUFromCores    float64 `json:"cpuFromCores"`
	CPUToCores      float64 `json:"cpuToCores"`
	MemFromBytes    uint64  `json:"memFromBytes"`
	MemToBytes      uint64  `json:"memToBytes"`
	SavingsUSDMonth float64 `json:"savingsUsdMonth"`
	Confidence      string  `json:"confidence"`
	Direction       string  `json:"direction"`
}

// Proposal is one requested change and its history.
type Proposal struct {
	ID                 string
	Cluster            string
	Kind               string
	Target             string
	Params             json.RawMessage
	Rationale          string
	Evidence           []Evidence
	Changes            []Change
	Summary            string
	ExpectedMonthlyUSD float64
	Risk               string
	State              string
	CreatedBy          string
	CreatedByRole      string
	CreatedAt          time.Time
	ExpiresAt          time.Time
	DecidedBy          string
	DecidedVia         string
	DecidedAt          *time.Time
	DecisionReason     string
	AppliedAt          *time.Time
	Result             string
	ChangeIDs          []string
	UpdatedAt          time.Time
}

// Open reports whether the proposal still blocks a duplicate.
func (p *Proposal) Open() bool {
	switch p.State {
	case StateProposed, StateApproved, StateApplying:
		return true
	}
	return false
}

// NeedsCluster reports whether applying the proposal is the operator's
// job (true) or the control plane's own (false).
func NeedsCluster(kind string) bool { return kind == KindRightsizingApply }

// Workload is a parsed rightsizing target.
type Workload struct {
	Namespace string
	Kind      string // Deployment | StatefulSet
	Name      string
}

func (w Workload) String() string { return w.Namespace + "/" + w.Kind + "/" + w.Name }

// ParseWorkload reads "<namespace>/<Kind>/<name>". Only the kinds the
// operator can resize are accepted.
func ParseWorkload(target string) (Workload, error) {
	parts := strings.Split(strings.TrimSpace(target), "/")
	if len(parts) != 3 {
		return Workload{}, fmt.Errorf("target %q: want <namespace>/<Kind>/<name>, e.g. shop/Deployment/cart", target)
	}
	w := Workload{Namespace: parts[0], Kind: parts[1], Name: parts[2]}
	switch strings.ToLower(w.Kind) {
	case "deployment":
		w.Kind = "Deployment"
	case "statefulset":
		w.Kind = "StatefulSet"
	default:
		return Workload{}, fmt.Errorf("target kind %q: only Deployment and StatefulSet can be rightsized", parts[1])
	}
	if !dnsLabel(w.Namespace) || !dnsName(w.Name) {
		return Workload{}, fmt.Errorf("target %q: namespace or name is not a valid Kubernetes name", target)
	}
	return w, nil
}

func dnsLabel(s string) bool { return dnsName(s) && len(s) <= 63 && !strings.Contains(s, ".") }

func dnsName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for i, c := range s {
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.'
		if !ok || ((i == 0 || i == len(s)-1) && (c == '-' || c == '.')) {
			return false
		}
	}
	return true
}

// DefaultProtectedNamespaces can never be the target of a proposal.
var DefaultProtectedNamespaces = []string{"kube-system", "kube-public", "kube-node-lease", "kubehero-system"}

// Protected reports whether ns matches one of the protected patterns
// (exact names or globs).
// A malformed pattern protects everything: a typo in the list must not
// silently leave a namespace open. BadPatterns names them at startup.
func Protected(ns string, patterns []string) bool {
	for _, p := range patterns {
		if p == ns {
			return true
		}
		if ok, err := path.Match(p, ns); ok || err != nil {
			return true
		}
	}
	return false
}

// BadPatterns returns the patterns that are not valid globs.
func BadPatterns(patterns []string) []string {
	var bad []string
	for _, p := range patterns {
		if _, err := path.Match(p, ""); err != nil {
			bad = append(bad, p)
		}
	}
	return bad
}

// EvidenceMeasurement marks the evidence KubeHero adds itself. Callers
// cannot file it, so a proposer cannot dress its own claim up as a
// measurement.
const EvidenceMeasurement = "measurement"

// MatchAny reports whether v matches one of the globs; an empty list
// matches everything (no restriction).
func MatchAny(v string, globs []string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, g := range globs {
		if g == v {
			return true
		}
		if ok, _ := path.Match(g, v); ok {
			return true
		}
	}
	return false
}

// SilenceParams is the params of a silence.create proposal.
type SilenceParams struct {
	Matchers map[string]string `json:"matchers,omitempty"`
	Duration string            `json:"duration"`
	Comment  string            `json:"comment,omitempty"`
}

// decodeStrict unmarshals JSON and refuses unknown fields, so a typo
// or an attempt to smuggle a field fails loudly.
func decodeStrict(raw []byte, into any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after the JSON object")
	}
	return nil
}

func emptyParams(raw []byte) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "{}" || s == "null"
}

// riskFor derives the reviewer-facing risk from measurement confidence.
func riskFor(changes []Change) string {
	risk := "low"
	for _, c := range changes {
		switch c.Confidence {
		case "high":
		case "medium":
			if risk == "low" {
				risk = "medium"
			}
		default:
			risk = "high"
		}
	}
	return risk
}

func trimFloat(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

func fmtCores(v float64) string {
	if v < 1 {
		return fmt.Sprintf("%dm", int(math.Round(v*1000)))
	}
	return trimFloat(v) + " cores"
}

func fmtBytes(b uint64) string {
	if b >= 1<<30 {
		return trimFloat(float64(b)/(1<<30)) + "Gi"
	}
	return fmt.Sprintf("%dMi", (b+(1<<19))>>20)
}

// summarize renders the one-line before/after a reviewer reads first.
func summarize(w Workload, changes []Change, savings float64) string {
	parts := make([]string, 0, len(changes))
	for _, c := range changes {
		parts = append(parts, fmt.Sprintf("%s: cpu %s to %s, memory %s to %s",
			c.Container, fmtCores(c.CPUFromCores), fmtCores(c.CPUToCores), fmtBytes(c.MemFromBytes), fmtBytes(c.MemToBytes)))
	}
	return fmt.Sprintf("%s · %s · saves about $%.0f a month", w, strings.Join(parts, "; "), savings)
}
