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

func (a *App) runCreate(ctx context.Context, common commonOptions, args []string) int {
	var (
		profile   string
		name      string
		repoURL   string
		gitRef    string
		mcps      stringListFlag
		presets   stringListFlag
		showToken bool
	)

	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	common.bindFlags(fs)
	fs.StringVar(&profile, "profile", "", "SandboxTemplate profile name (required)")
	fs.StringVar(&name, "name", "", "Kennel sandbox name (required)")
	fs.StringVar(&repoURL, "repo", "", "Git repository URL to clone")
	fs.StringVar(&gitRef, "git-ref", "", "Git branch, tag, or commit ref (requires --repo)")
	fs.Var(&mcps, "mcp", "MCP server name (repeatable or comma-separated)")
	fs.Var(&presets, "preset", "Preset ID (repeatable or comma-separated)")
	fs.BoolVar(&showToken, "show-token", false, "Print the minted router token in plaintext (redacted by default)")

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSubcommandUsage(a.stdout(), "Usage: agent-farm create --profile <profile> --name <name> [flags]\n\nCreate a Kennel sandbox via sandbox-controlplane.", fs)
			return ExitOK
		}
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}
	if len(pos) > 0 {
		fmt.Fprintf(a.stderr(), "error: create accepts no positional arguments, got %q\n", strings.Join(pos, " "))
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
	if strings.TrimSpace(profile) == "" {
		fmt.Fprintln(a.stderr(), "error: --profile is required")
		return ExitUsage
	}
	if strings.TrimSpace(name) == "" {
		fmt.Fprintln(a.stderr(), "error: --name is required")
		return ExitUsage
	}
	if strings.TrimSpace(gitRef) != "" && strings.TrimSpace(repoURL) == "" {
		fmt.Fprintln(a.stderr(), "error: --git-ref requires --repo")
		return ExitUsage
	}

	cpClient, err := NewControlPlaneClient(common.controlplaneURL, common.token, a.httpClient())
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}

	resp, err := cpClient.CreateSandbox(ctx, controlplane.CreateSandboxRequest{
		Profile:        strings.TrimSpace(profile),
		Name:           strings.TrimSpace(name),
		RepoURL:        strings.TrimSpace(repoURL),
		GitRef:         strings.TrimSpace(gitRef),
		MCPServerNames: []string(mcps),
		Presets:        []string(presets),
	})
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

	tokenDisplay := "[REDACTED]"
	if showToken {
		tokenDisplay = resp.Token
	}

	tw := tabwriter.NewWriter(a.stdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Namespace:\t%s\n", resp.Namespace)
	fmt.Fprintf(tw, "Kennel:\t%s\n", resp.KennelName)
	fmt.Fprintf(tw, "ExpiresAt:\t%s\n", formatUnixRFC3339(resp.ExpiresAtUnix))
	fmt.Fprintf(tw, "Token:\t%s\n", tokenDisplay)
	_ = tw.Flush()
	return ExitOK
}
