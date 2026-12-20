// SPDX-License-Identifier: BUSL-1.1
// Copyright (c) KubeHero contributors

package actions

import (
	"net/http"
	"path"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1/kuberov1connect"
)

type bearer struct {
	token string
	inner http.RoundTripper
}

func (t bearer) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.token != "" {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.inner.RoundTrip(req)
}

// NewClient builds the ActionService client: Connect JSON with the
// operator's bearer token, like its other control-plane calls.
func NewClient(baseURL, token string) API {
	return kuberov1connect.NewActionServiceClient(
		&http.Client{Timeout: 20 * time.Second, Transport: bearer{token: token, inner: http.DefaultTransport}},
		strings.TrimRight(baseURL, "/"),
		connect.WithProtoJSON(),
		connect.WithReadMaxBytes(4<<20),
	)
}

// ParseProtected is the built-in protected list plus a comma-separated
// extra list (names or globs). Built-in entries cannot be removed.
func ParseProtected(extra string) []string {
	out := append([]string(nil), DefaultProtected...)
	seen := map[string]bool{}
	for _, n := range out {
		seen[n] = true
	}
	for _, n := range strings.Split(extra, ",") {
		if n = strings.TrimSpace(n); n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// BadPatterns returns the patterns that are not valid globs. A
// malformed pattern protects every namespace (see Syncer.protected).
func BadPatterns(patterns []string) []string {
	var bad []string
	for _, p := range patterns {
		if _, err := path.Match(p, ""); err != nil {
			bad = append(bad, p)
		}
	}
	return bad
}
