package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	checkPass = "PASS"
	checkFail = "FAIL"
	checkWarn = "WARN"
)

type doctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type doctorReport struct {
	Healthy bool          `json:"healthy"`
	Checks  []doctorCheck `json:"checks"`
}

func (a *App) runDoctor(ctx context.Context, common commonOptions, args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	common.bindFlags(fs)

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSubcommandUsage(a.stdout(), "Usage: agent-farm doctor [flags]\n\nCheck Kubernetes connectivity, namespace/User readiness, controlplane probes, and auth token.", fs)
			return ExitOK
		}
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}
	if len(pos) > 0 {
		fmt.Fprintf(a.stderr(), "error: doctor accepts no positional arguments, got %q\n", strings.Join(pos, " "))
		return ExitUsage
	}

	ns, err := common.resolveNamespace()
	if err != nil {
		fmt.Fprintf(a.stderr(), "error: %v\n", err)
		return ExitUsage
	}

	var checks []doctorCheck

	// 1. kubeconfig (+ connectivity)
	k8sClient, k8sErr := a.kubeClient(common.kubeconfig)
	if k8sErr != nil {
		checks = append(checks, doctorCheck{
			Name:    "kubeconfig",
			Status:  checkFail,
			Message: sanitizeSecret(k8sErr.Error(), common.token),
		})
	} else {
		var (
			nsObj     corev1.Namespace
			nsGetErr  error
			connCheck doctorCheck
			nsQueried bool
		)
		if ns != "" {
			nsGetErr = k8sClient.Get(ctx, types.NamespacedName{Name: ns}, &nsObj)
			nsQueried = true
			if nsGetErr == nil || apierrors.IsNotFound(nsGetErr) {
				connCheck = doctorCheck{Name: "kubeconfig", Status: checkPass, Message: "connected to cluster"}
			} else {
				connCheck = doctorCheck{
					Name:    "kubeconfig",
					Status:  checkFail,
					Message: sanitizeSecret(fmt.Sprintf("query namespace %q failed: %v", ns, nsGetErr), common.token),
				}
			}
		} else {
			var users agentfarmv1alpha1.UserList
			if err := k8sClient.List(ctx, &users, client.Limit(1)); err != nil {
				connCheck = doctorCheck{
					Name:    "kubeconfig",
					Status:  checkFail,
					Message: sanitizeSecret(fmt.Sprintf("cluster query failed: %v", err), common.token),
				}
			} else {
				connCheck = doctorCheck{Name: "kubeconfig", Status: checkPass, Message: "connected to cluster"}
			}
		}
		checks = append(checks, connCheck)

		// 2. namespace (when --namespace or --subject is provided)
		if ns != "" {
			if !nsQueried {
				nsGetErr = k8sClient.Get(ctx, types.NamespacedName{Name: ns}, &nsObj)
			}
			switch {
			case nsGetErr != nil:
				checks = append(checks, doctorCheck{
					Name:    "namespace",
					Status:  checkFail,
					Message: sanitizeSecret(fmt.Sprintf("namespace %q: %v", ns, nsGetErr), common.token),
				})
			case nsObj.Status.Phase != corev1.NamespaceActive:
				checks = append(checks, doctorCheck{
					Name:    "namespace",
					Status:  checkFail,
					Message: fmt.Sprintf("namespace %q phase is %q, expected Active", ns, nsObj.Status.Phase),
				})
			default:
				checks = append(checks, doctorCheck{
					Name:    "namespace",
					Status:  checkPass,
					Message: fmt.Sprintf("namespace %q is Active", ns),
				})
			}

			// 3. user (when --namespace or --subject is provided)
			var userObj agentfarmv1alpha1.User
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: ns}, &userObj); err != nil {
				checks = append(checks, doctorCheck{
					Name:    "user",
					Status:  checkFail,
					Message: sanitizeSecret(fmt.Sprintf("User %q: %v", ns, err), common.token),
				})
			} else {
				cond := meta.FindStatusCondition(userObj.Status.Conditions, "Ready")
				if cond != nil && cond.Status == metav1.ConditionTrue {
					checks = append(checks, doctorCheck{
						Name:    "user",
						Status:  checkPass,
						Message: fmt.Sprintf("User %q is Ready", ns),
					})
				} else {
					msg := fmt.Sprintf("User %q Ready condition is not True", ns)
					if cond != nil {
						msg = fmt.Sprintf("User %q Ready=%s (%s)", ns, cond.Status, cond.Reason)
						if cond.Message != "" {
							msg += ": " + cond.Message
						}
					}
					checks = append(checks, doctorCheck{
						Name:    "user",
						Status:  checkFail,
						Message: msg,
					})
				}
			}
		}
	}

	// 4 & 5. controlplane-healthz and controlplane-readyz (when --controlplane-url is provided)
	cpURL := strings.TrimSpace(common.controlplaneURL)
	if cpURL != "" {
		cpClient, err := NewControlPlaneClient(cpURL, common.token, a.httpClient())
		if err != nil {
			errMsg := sanitizeSecret(err.Error(), common.token)
			checks = append(checks,
				doctorCheck{Name: "controlplane-healthz", Status: checkFail, Message: errMsg},
				doctorCheck{Name: "controlplane-readyz", Status: checkFail, Message: errMsg},
			)
		} else {
			if err := cpClient.Healthz(ctx); err != nil {
				checks = append(checks, doctorCheck{
					Name:    "controlplane-healthz",
					Status:  checkFail,
					Message: err.Error(),
				})
			} else {
				checks = append(checks, doctorCheck{
					Name:    "controlplane-healthz",
					Status:  checkPass,
					Message: "HTTP 200 OK",
				})
			}

			if err := cpClient.Readyz(ctx); err != nil {
				checks = append(checks, doctorCheck{
					Name:    "controlplane-readyz",
					Status:  checkFail,
					Message: err.Error(),
				})
			} else {
				checks = append(checks, doctorCheck{
					Name:    "controlplane-readyz",
					Status:  checkPass,
					Message: "HTTP 200 OK",
				})
			}
		}
	}

	// 6. auth-token (never prints token value)
	if strings.TrimSpace(common.token) != "" {
		checks = append(checks, doctorCheck{
			Name:    "auth-token",
			Status:  checkPass,
			Message: "configured",
		})
	} else {
		msg := "AGENTFARM_TOKEN / --token is not set"
		if cpURL == "" {
			msg = "not set (required for controlplane commands)"
		}
		checks = append(checks, doctorCheck{
			Name:    "auth-token",
			Status:  checkWarn,
			Message: msg,
		})
	}

	healthy := true
	for _, c := range checks {
		if c.Status == checkFail {
			healthy = false
			break
		}
	}

	report := doctorReport{
		Healthy: healthy,
		Checks:  checks,
	}

	if common.jsonOut {
		if err := writeJSONOutput(a.stdout(), report); err != nil {
			fmt.Fprintf(a.stderr(), "error: write json: %v\n", err)
			return ExitError
		}
	} else {
		tw := tabwriter.NewWriter(a.stdout(), 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "CHECK\tSTATUS\tMESSAGE")
		for _, c := range checks {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Name, c.Status, dashIfEmpty(c.Message))
		}
		_ = tw.Flush()
	}

	if !healthy {
		return ExitError
	}
	return ExitOK
}
