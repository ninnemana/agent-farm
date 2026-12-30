package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

func (a *App) runLogin(ctx context.Context, common commonOptions, args []string) int {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	common.bindFlags(fs)

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSubcommandUsage(a.stdout(), "Usage: agent-farm login [flags]\n\nOnboard the authenticated user via sandbox-controlplane.", fs)
			return ExitOK
		}
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}
	if len(pos) > 0 {
		fmt.Fprintf(a.stderr(), "error: login accepts no positional arguments, got %q\n", strings.Join(pos, " "))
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

	cpClient, err := NewControlPlaneClient(common.controlplaneURL, common.token, a.httpClient())
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}

	resp, err := cpClient.OnboardUser(ctx)
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitError
	}

	if common.jsonOut {
		if err := writeJSONOutput(a.stdout(), resp); err != nil {
			fmt.Fprintf(a.stderr(), "error: write json: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	tw := tabwriter.NewWriter(a.stdout(), 0, 0, 2, ' ', 0)
	team := resp.Team
	if team == "" {
		team = "-"
	}
	fmt.Fprintf(tw, "Name:\t%s\n", resp.Name)
	fmt.Fprintf(tw, "Namespace:\t%s\n", resp.Namespace)
	fmt.Fprintf(tw, "Subject:\t%s\n", resp.Subject)
	fmt.Fprintf(tw, "Email:\t%s\n", resp.Email)
	fmt.Fprintf(tw, "Team:\t%s\n", team)
	if resp.DisplayName != "" {
		fmt.Fprintf(tw, "DisplayName:\t%s\n", resp.DisplayName)
	}
	_ = tw.Flush()
	return ExitOK
}
