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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var whyConditionOrder = []string{
	"CredentialsSynced",
	"GatewayKeyReady",
	"PresetsReady",
	"SandboxReady",
	"Ready",
	"ExpiringSoon",
}

type whyCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type whyUserSummary struct {
	Name    string        `json:"name"`
	Found   bool          `json:"found"`
	Ready   *whyCondition `json:"ready,omitempty"`
	Warning string        `json:"warning,omitempty"`
}

type whyRootCause struct {
	Source  string `json:"source"`
	Type    string `json:"type"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type whyReport struct {
	Namespace     string         `json:"namespace"`
	Kennel        string         `json:"kennel"`
	Phase         string         `json:"phase"`
	OperatingMode string         `json:"operatingMode,omitempty"`
	ExpiresAt     string         `json:"expiresAt,omitempty"`
	APIURL        string         `json:"apiURL,omitempty"`
	SandboxRef    string         `json:"sandboxRef,omitempty"`
	User          whyUserSummary `json:"user"`
	Conditions    []whyCondition `json:"conditions"`
	Healthy       bool           `json:"healthy"`
	RootCause     *whyRootCause  `json:"rootCause,omitempty"`
}

func (a *App) runWhy(ctx context.Context, common commonOptions, args []string) int {
	fs := flag.NewFlagSet("why", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	common.bindFlags(fs)

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSubcommandUsage(a.stdout(), "Usage: agent-farm why <kennel-name> (-n <namespace> | --subject <subject>) [flags]\n\nWalk User and Kennel conditions in dependency order to diagnose root cause.", fs)
			return ExitOK
		}
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(a.stderr(), "error: why requires exactly one positional argument: <kennel-name>")
		return ExitUsage
	}
	kennelName := strings.TrimSpace(pos[0])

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

	var kennel agentfarmv1alpha1.Kennel
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: kennelName}, &kennel); err != nil {
		fmt.Fprintf(a.stderr(), "error: get kennel %s/%s: %v\n", ns, kennelName, err)
		return ExitError
	}

	userSummary := whyUserSummary{Name: ns}
	var user agentfarmv1alpha1.User
	if err := k8sClient.Get(ctx, types.NamespacedName{Name: ns}, &user); err == nil {
		userSummary.Found = true
		if cond := meta.FindStatusCondition(user.Status.Conditions, "Ready"); cond != nil {
			userSummary.Ready = &whyCondition{
				Type:    cond.Type,
				Status:  string(cond.Status),
				Reason:  cond.Reason,
				Message: cond.Message,
			}
		}
	} else if !apierrors.IsNotFound(err) {
		userSummary.Warning = fmt.Sprintf("unable to read User %q: %v", ns, err)
	}

	orderedConds := orderWhyConditions(kennel.Status.Conditions)

	report := buildWhyReport(&kennel, userSummary, orderedConds)

	if common.jsonOut {
		if err := writeJSONOutput(a.stdout(), report); err != nil {
			fmt.Fprintf(a.stderr(), "error: write json: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	printWhyReport(a.stdout(), report)
	return ExitOK
}

func orderWhyConditions(conds []metav1.Condition) []whyCondition {
	byType := make(map[string]metav1.Condition, len(conds))
	for _, c := range conds {
		byType[c.Type] = c
	}

	seen := make(map[string]bool, len(whyConditionOrder))
	ordered := make([]whyCondition, 0, len(conds))
	for _, typ := range whyConditionOrder {
		seen[typ] = true
		if c, ok := byType[typ]; ok {
			ordered = append(ordered, whyCondition{
				Type:    c.Type,
				Status:  string(c.Status),
				Reason:  c.Reason,
				Message: c.Message,
			})
		}
	}

	var extras []string
	for typ := range byType {
		if !seen[typ] {
			extras = append(extras, typ)
		}
	}
	sort.Strings(extras)
	for _, typ := range extras {
		c := byType[typ]
		ordered = append(ordered, whyCondition{
			Type:    c.Type,
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: c.Message,
		})
	}
	return ordered
}

func buildWhyReport(kennel *agentfarmv1alpha1.Kennel, userSummary whyUserSummary, orderedConds []whyCondition) whyReport {
	phase := string(kennel.Status.Phase)
	if phase == "" {
		phase = string(agentfarmv1alpha1.KennelPhasePending)
	}
	var expiresAt string
	if kennel.Status.ExpiresAt != nil {
		expiresAt = kennel.Status.ExpiresAt.UTC().Format(time.RFC3339)
	} else if kennel.Spec.ShutdownTime != nil {
		expiresAt = kennel.Spec.ShutdownTime.UTC().Format(time.RFC3339)
	}
	var sandboxRef string
	if kennel.Status.SandboxRef != nil {
		sandboxRef = kennel.Status.SandboxRef.Name
	}

	readyCond := meta.FindStatusCondition(kennel.Status.Conditions, "Ready")
	healthy := readyCond != nil && readyCond.Status == metav1.ConditionTrue

	var rootCause *whyRootCause
	if !healthy {
		if userSummary.Found && userSummary.Ready != nil && userSummary.Ready.Status == string(metav1.ConditionFalse) {
			rootCause = &whyRootCause{
				Source:  "User",
				Type:    userSummary.Ready.Type,
				Reason:  userSummary.Ready.Reason,
				Message: userSummary.Ready.Message,
			}
		} else {
			for _, c := range orderedConds {
				if c.Type == "ExpiringSoon" || c.Type == "Ready" {
					continue
				}
				if c.Status == string(metav1.ConditionFalse) {
					rootCause = &whyRootCause{
						Source:  "Kennel",
						Type:    c.Type,
						Reason:  c.Reason,
						Message: c.Message,
					}
					break
				}
			}
			if rootCause == nil {
				for _, c := range orderedConds {
					if c.Type == "Ready" && c.Status == string(metav1.ConditionFalse) {
						rootCause = &whyRootCause{
							Source:  "Kennel",
							Type:    c.Type,
							Reason:  c.Reason,
							Message: c.Message,
						}
						break
					}
				}
			}
		}
	}

	return whyReport{
		Namespace:     kennel.Namespace,
		Kennel:        kennel.Name,
		Phase:         phase,
		OperatingMode: string(kennel.Spec.OperatingMode),
		ExpiresAt:     expiresAt,
		APIURL:        kennel.Status.APIURL,
		SandboxRef:    sandboxRef,
		User:          userSummary,
		Conditions:    orderedConds,
		Healthy:       healthy,
		RootCause:     rootCause,
	}
}

func printWhyReport(w io.Writer, r whyReport) {
	fmt.Fprintln(w, "User:")
	if r.User.Found {
		if r.User.Ready != nil {
			fmt.Fprintf(w, "  %s  Ready=%s", r.User.Name, r.User.Ready.Status)
			if r.User.Ready.Reason != "" {
				fmt.Fprintf(w, " (%s)", r.User.Ready.Reason)
			}
			if r.User.Ready.Message != "" {
				fmt.Fprintf(w, ": %s", r.User.Ready.Message)
			}
			fmt.Fprintln(w)
		} else {
			fmt.Fprintf(w, "  %s  Ready=Unknown\n", r.User.Name)
		}
	} else if r.User.Warning != "" {
		fmt.Fprintf(w, "  %s  (%s)\n", r.User.Name, r.User.Warning)
	} else {
		fmt.Fprintf(w, "  %s  not found\n", r.User.Name)
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "Kennel:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "  Namespace:\t%s\n", r.Namespace)
	fmt.Fprintf(tw, "  Name:\t%s\n", r.Kennel)
	fmt.Fprintf(tw, "  Phase:\t%s\n", r.Phase)
	fmt.Fprintf(tw, "  OperatingMode:\t%s\n", dashIfEmpty(r.OperatingMode))
	fmt.Fprintf(tw, "  ExpiresAt:\t%s\n", dashIfEmpty(r.ExpiresAt))
	fmt.Fprintf(tw, "  APIURL:\t%s\n", dashIfEmpty(r.APIURL))
	fmt.Fprintf(tw, "  SandboxRef:\t%s\n", dashIfEmpty(r.SandboxRef))
	_ = tw.Flush()

	fmt.Fprintln(w)
	fmt.Fprintln(w, "Conditions:")
	if len(r.Conditions) == 0 {
		fmt.Fprintln(w, "  (none)")
	} else {
		ctw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(ctw, "  TYPE\tSTATUS\tREASON\tMESSAGE")
		for _, c := range r.Conditions {
			fmt.Fprintf(ctw, "  %s\t%s\t%s\t%s\n",
				c.Type, c.Status, dashIfEmpty(c.Reason), dashIfEmpty(c.Message))
		}
		_ = ctw.Flush()
	}

	fmt.Fprintln(w)
	if r.Healthy {
		fmt.Fprintln(w, "Root Cause: Healthy")
		return
	}
	if r.RootCause != nil {
		label := r.RootCause.Type
		if r.RootCause.Source == "User" {
			label = "User/" + r.RootCause.Type
		}
		fmt.Fprintf(w, "Root Cause: %s", label)
		if r.RootCause.Reason != "" {
			fmt.Fprintf(w, " (%s)", r.RootCause.Reason)
		}
		if r.RootCause.Message != "" {
			fmt.Fprintf(w, ": %s", r.RootCause.Message)
		}
		fmt.Fprintln(w)
		return
	}
	fmt.Fprintf(w, "Root Cause: Pending (phase=%s, no blocking False condition reported yet)\n", r.Phase)
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
