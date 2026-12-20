// SPDX-License-Identifier: Apache-2.0
// Copyright (c) KubeHero contributors

package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	khfmt "github.com/kubehero-io/platform/cli/kubehero/internal/fmt"
	kuberov1 "github.com/kubehero-io/platform/packages/proto/gen/go/kubehero/v1"
)

type ctxT = context.Context

// tokens manages API tokens stored (hashed) in the control plane's
// database. Admin only.
func tokensCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "tokens",
		Aliases: []string{"token"},
		Short:   "Create, list and revoke API tokens (admin)",
		Long: `Managed tokens have a name, a role, an expiry and, for agents, scopes.
The secret is shown once, when the token is created; KubeHero keeps
only its hash.

The agent role reads what a viewer reads and can file proposals. It
cannot approve one, change a rule, or create a token.`,
		Example: `  kubehero tokens create finops-bot --role agent --namespace 'shop' --namespace 'staging-*' --expires 30d
  kubehero tokens list
  kubehero tokens revoke finops-bot`,
	}
	c.AddCommand(tokensCreateCmd(), tokensListCmd(), tokensRevokeCmd())
	return c
}

func tokensCreateCmd() *cobra.Command {
	var role, expires string
	var clusters, namespaces, kinds []string
	c := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a token and print its secret once",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch role {
			case "agent", "viewer", "member", "auditor", "admin":
			default:
				return errors.New("--role must be agent, viewer, member, auditor or admin")
			}
			cl, cfg, err := signalClients()
			if err != nil {
				return err
			}
			ctx, cancel := unaryCtx(cmd)
			defer cancel()
			res, err := cl.Tokens.CreateToken(ctx, connect.NewRequest(&kuberov1.CreateTokenRequest{
				Name: args[0], Role: role, ExpiresIn: expires, Clusters: clusters, Namespaces: namespaces, Kinds: kinds,
			}))
			if err != nil {
				return err
			}
			if structuredOutput(cfg) {
				return render(cmd, cfg, nil, res.Msg)
			}
			t := res.Msg.GetToken()
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Token %s (%s), expires %s\n", t.GetName(), t.GetRole(), t.GetExpiresAt())
			if s := scopeString(t); s != "" {
				fmt.Fprintf(out, "Limited to: %s\n", s)
			}
			fmt.Fprintf(out, "\n%s\n\nThis is the only time the secret is shown. Store it now.\n", res.Msg.GetSecret())
			if t.GetRole() == "agent" {
				fmt.Fprintf(out, "\nGive it to an agent:\n  KUBEHERO_ENDPOINT=%s KUBEHERO_TOKEN=<secret> kubehero mcp --allow-proposals\n", cfg.Endpoint)
			}
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&role, "role", "agent", "agent | viewer | member | auditor | admin")
	f.StringVar(&expires, "expires", "", "Lifetime, e.g. 30d or 720h (agent: default 30d, at most 90d; others: at most 366d)")
	f.StringArrayVar(&clusters, "cluster", nil, "Agent only: limit to this cluster id (repeatable)")
	f.StringArrayVar(&namespaces, "namespace", nil, "Agent only: limit to this namespace or glob (repeatable)")
	f.StringArrayVar(&kinds, "kind", nil, "Agent only: limit to this proposal kind (repeatable)")
	return c
}

func scopeString(t *kuberov1.ApiToken) string {
	var parts []string
	if v := t.GetClusters(); len(v) > 0 {
		parts = append(parts, "clusters "+strings.Join(v, ","))
	}
	if v := t.GetNamespaces(); len(v) > 0 {
		parts = append(parts, "namespaces "+strings.Join(v, ","))
	}
	if v := t.GetKinds(); len(v) > 0 {
		parts = append(parts, "kinds "+strings.Join(v, ","))
	}
	return strings.Join(parts, " · ")
}

func tokensListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List tokens (never their secrets)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, cfg, err := signalClients()
			if err != nil {
				return err
			}
			ctx, cancel := unaryCtx(cmd)
			defer cancel()
			res, err := cl.Tokens.ListTokens(ctx, connect.NewRequest(&kuberov1.ListTokensRequest{}))
			if err != nil {
				return err
			}
			now := time.Now()
			rows := make([]*khfmt.Row, 0, len(res.Msg.GetTokens()))
			for _, t := range res.Msg.GetTokens() {
				status := "live"
				switch exp, _ := time.Parse(time.RFC3339, t.GetExpiresAt()); {
				case t.GetRevokedAt() != "":
					status = "revoked"
				case !exp.IsZero() && now.After(exp):
					status = "expired"
				}
				used := "never"
				if t.GetLastUsedAt() != "" {
					used = since(t.GetLastUsedAt(), now)
				}
				rows = append(rows, khfmt.NewRow().
					Set("name", t.GetName()).
					Set("role", t.GetRole()).
					Set("status", status).
					Set("expires", since(t.GetExpiresAt(), now)).
					Set("last used", used).
					Set("scopes", scopeString(t)).
					Set("created by", t.GetCreatedBy()).
					Set("id", t.GetId()))
			}
			return render(cmd, cfg, rows, res.Msg)
		},
	}
}

func tokensRevokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <name-or-id>",
		Short: "Revoke a token. It stops working within seconds",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cl, cfg, err := signalClients()
			if err != nil {
				return err
			}
			ctx, cancel := unaryCtx(cmd)
			defer cancel()
			res, err := cl.Tokens.RevokeToken(ctx, connect.NewRequest(&kuberov1.RevokeTokenRequest{Id: args[0]}))
			if err != nil {
				return err
			}
			if structuredOutput(cfg) {
				return render(cmd, cfg, nil, res.Msg)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Revoked %s. It stops authenticating within 15 seconds.\n", res.Msg.GetToken().GetName())
			return nil
		},
	}
}
