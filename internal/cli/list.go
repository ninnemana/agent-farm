package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type listItem struct {
	Name          string `json:"name"`
	Namespace     string `json:"namespace"`
	Phase         string `json:"phase"`
	Ready         string `json:"ready"`
	OperatingMode string `json:"operatingMode,omitempty"`
	ExpiresAt     string `json:"expiresAt,omitempty"`
	APIURL        string `json:"apiURL,omitempty"`
}

func (a *App) runList(ctx context.Context, common commonOptions, args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	common.bindFlags(fs)

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSubcommandUsage(a.stdout(), "Usage: agent-farm list (-n <namespace> | --subject <subject>) [flags]\n\nList Kennels directly from Kubernetes.", fs)
			return ExitOK
		}
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}
	if len(pos) > 0 {
		fmt.Fprintf(a.stderr(), "error: list accepts no positional arguments, got %q\n", strings.Join(pos, " "))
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

	k8sClient, err := a.kubeClient(common.kubeconfig)
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitError
	}

	var kennelList agentfarmv1alpha1.KennelList
	if err := k8sClient.List(ctx, &kennelList, client.InNamespace(ns)); err != nil {
		fmt.Fprintf(a.stderr(), "error: list kennels in namespace %q: %v\n", ns, err)
		return ExitError
	}

	sort.Slice(kennelList.Items, func(i, j int) bool {
		return kennelList.Items[i].Name < kennelList.Items[j].Name
	})

	items := make([]listItem, 0, len(kennelList.Items))
	for i := range kennelList.Items {
		k := &kennelList.Items[i]
		phase := string(k.Status.Phase)
		if phase == "" {
			phase = "-"
		}
		ready := "Unknown"
		if cond := meta.FindStatusCondition(k.Status.Conditions, "Ready"); cond != nil {
			ready = string(cond.Status)
		}
		mode := string(k.Spec.OperatingMode)
		var expires string
		if k.Status.ExpiresAt != nil {
			expires = k.Status.ExpiresAt.UTC().Format(time.RFC3339)
		} else if k.Spec.ShutdownTime != nil {
			expires = k.Spec.ShutdownTime.UTC().Format(time.RFC3339)
		}
		items = append(items, listItem{
			Name:          k.Name,
			Namespace:     k.Namespace,
			Phase:         phase,
			Ready:         ready,
			OperatingMode: mode,
			ExpiresAt:     expires,
			APIURL:        k.Status.APIURL,
		})
	}

	if common.jsonOut {
		if err := writeJSONOutput(a.stdout(), items); err != nil {
			fmt.Fprintf(a.stderr(), "error: write json: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	tw := tabwriter.NewWriter(a.stdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tPHASE\tREADY\tMODE\tEXPIRES\tAPI_URL")
	for _, item := range items {
		mode := item.OperatingMode
		if mode == "" {
			mode = "-"
		}
		expires := item.ExpiresAt
		if expires == "" {
			expires = "-"
		}
		apiURL := item.APIURL
		if apiURL == "" {
			apiURL = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			item.Name, item.Phase, item.Ready, mode, expires, apiURL)
	}
	_ = tw.Flush()
	return ExitOK
}
