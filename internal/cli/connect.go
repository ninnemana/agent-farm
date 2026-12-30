package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/agent-farm/agent-farm/internal/controlplane"
)

type connectOutput struct {
	Namespace     string `json:"namespace"`
	KennelName    string `json:"kennelName"`
	Token         string `json:"token"`
	ExpiresAtUnix int64  `json:"expiresAtUnix"`
}

func (a *App) runConnect(ctx context.Context, common commonOptions, args []string) int {
	var (
		port      int
		method    string
		path      string
		tokenOnly bool
		showToken bool
	)

	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	common.bindFlags(fs)
	fs.IntVar(&port, "port", 0, "Target container port for route-scoped tokens (1-65535)")
	fs.StringVar(&method, "method", "", "HTTP method for route-scoped tokens (requires --port and --path)")
	fs.StringVar(&path, "path", "", "HTTP path for route-scoped tokens (requires --port and --method)")
	fs.BoolVar(&tokenOnly, "token-only", false, "Print only the minted router token to stdout")
	fs.BoolVar(&showToken, "show-token", true, "Print the minted router token in human output (set false to redact)")

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSubcommandUsage(a.stdout(), "Usage: agent-farm connect <kennel-name> (-n <namespace> | --subject <subject>) [flags]\n\nMint a short-lived router token for a Kennel via sandbox-controlplane.", fs)
			return ExitOK
		}
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(a.stderr(), "error: connect requires exactly one positional argument: <kennel-name>")
		return ExitUsage
	}
	kennelName := strings.TrimSpace(pos[0])

	if tokenOnly && common.jsonOut {
		fmt.Fprintln(a.stderr(), "error: --token-only and --json cannot be used together")
		return ExitUsage
	}
	if tokenOnly && !showToken {
		fmt.Fprintln(a.stderr(), "error: --token-only cannot be combined with --show-token=false")
		return ExitUsage
	}

	if strings.TrimSpace(common.controlplaneURL) == "" {
		fmt.Fprintln(a.stderr(), "error: --controlplane-url or AGENTFARM_CONTROLPLANE_URL is required")
		return ExitUsage
	}
	if strings.TrimSpace(common.token) == "" {
		fmt.Fprintln(a.stderr(), "error: --token or AGENTFARM_TOKEN is required")
		return ExitUsage
	}

	ns, err := common.resolveNamespace()
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}
	if ns == "" {
		fmt.Fprintln(a.stderr(), "error: --namespace (-n) or --subject is required")
		return ExitUsage
	}

	method = strings.TrimSpace(method)
	path = strings.TrimSpace(path)
	routeScoped := port != 0 || method != "" || path != ""
	if routeScoped {
		if port < 1 || port > 65535 {
			fmt.Fprintln(a.stderr(), "error: --port must be between 1 and 65535 when minting a route-scoped token")
			return ExitUsage
		}
		if method == "" || path == "" {
			fmt.Fprintln(a.stderr(), "error: --port, --method, and --path must all be provided for route-scoped tokens")
			return ExitUsage
		}
	}

	cpClient, err := NewControlPlaneClient(common.controlplaneURL, common.token, a.httpClient())
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}

	resp, err := cpClient.MintToken(ctx, controlplane.MintTokenRequest{
		Namespace:  ns,
		KennelName: kennelName,
		Port:       int32(port),
		Method:     method,
		Path:       path,
	})
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitError
	}

	if tokenOnly {
		fmt.Fprintln(a.stdout(), resp.Token)
		return ExitOK
	}

	out := connectOutput{
		Namespace:     ns,
		KennelName:    kennelName,
		Token:         resp.Token,
		ExpiresAtUnix: resp.ExpiresAtUnix,
	}
	if common.jsonOut {
		if err := writeJSONOutput(a.stdout(), out); err != nil {
			fmt.Fprintf(a.stderr(), "error: write json: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	tokenDisplay := resp.Token
	if !showToken {
		tokenDisplay = "[REDACTED]"
	}
	tw := tabwriter.NewWriter(a.stdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Namespace:\t%s\n", out.Namespace)
	fmt.Fprintf(tw, "Kennel:\t%s\n", out.KennelName)
	fmt.Fprintf(tw, "ExpiresAt:\t%s\n", formatUnixRFC3339(out.ExpiresAtUnix))
	fmt.Fprintf(tw, "Token:\t%s\n", tokenDisplay)
	_ = tw.Flush()
	return ExitOK
}
