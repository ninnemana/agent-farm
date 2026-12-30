package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2

	defaultHTTPTimeout = 15 * time.Second
)

// App wires all external dependencies for the agent-farm CLI so every subcommand
// can be tested deterministically with httptest servers and fake Kubernetes clients.
type App struct {
	Stdout            io.Writer
	Stderr            io.Writer
	HTTPClient        *http.Client
	KubeClientFactory func(kubeconfigPath string) (client.Client, error)
	Getenv            func(string) string
}

// NewApp returns an App configured with standard OS/network/Kubernetes defaults.
func NewApp() *App {
	return &App{
		Stdout:            os.Stdout,
		Stderr:            os.Stderr,
		HTTPClient:        &http.Client{Timeout: defaultHTTPTimeout},
		KubeClientFactory: DefaultKubeClient,
		Getenv:            os.Getenv,
	}
}

func (a *App) stdout() io.Writer {
	if a != nil && a.Stdout != nil {
		return a.Stdout
	}
	return os.Stdout
}

func (a *App) stderr() io.Writer {
	if a != nil && a.Stderr != nil {
		return a.Stderr
	}
	return os.Stderr
}

func (a *App) httpClient() *http.Client {
	if a != nil && a.HTTPClient != nil {
		return a.HTTPClient
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func (a *App) getenv(key string) string {
	if a != nil && a.Getenv != nil {
		return a.Getenv(key)
	}
	return os.Getenv(key)
}

func (a *App) kubeClient(kubeconfigPath string) (client.Client, error) {
	if a != nil && a.KubeClientFactory != nil {
		return a.KubeClientFactory(kubeconfigPath)
	}
	return DefaultKubeClient(kubeconfigPath)
}

// DefaultKubeClient builds a controller-runtime Kubernetes client from kubeconfigPath
// (or default clientcmd / in-cluster config when empty) with corev1 and agentfarm v1alpha1 registered.
func DefaultKubeClient(kubeconfigPath string) (client.Client, error) {
	var (
		cfg *rest.Config
		err error
	)
	trimmed := strings.TrimSpace(kubeconfigPath)
	if trimmed != "" {
		rules := clientcmd.NewDefaultClientConfigLoadingRules()
		parts := filepath.SplitList(trimmed)
		if len(parts) > 1 {
			rules.Precedence = parts
		} else {
			rules.ExplicitPath = trimmed
		}
		cfg, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).ClientConfig()
	} else {
		cfg, err = ctrl.GetConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig: %w", err)
	}

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register core/v1 scheme: %w", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register agentfarm v1alpha1 scheme: %w", err)
	}

	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("create kubernetes client: %w", err)
	}
	return cl, nil
}

type commonOptions struct {
	controlplaneURL string
	token           string
	kubeconfig      string
	namespace       string
	subject         string
	jsonOut         bool
}

func (a *App) defaultCommonOptions() commonOptions {
	return commonOptions{
		controlplaneURL: strings.TrimSpace(a.getenv("AGENTFARM_CONTROLPLANE_URL")),
		token:           strings.TrimSpace(a.getenv("AGENTFARM_TOKEN")),
		kubeconfig:      strings.TrimSpace(a.getenv("KUBECONFIG")),
	}
}

func (c *commonOptions) bindFlags(fs *flag.FlagSet) {
	fs.StringVar(&c.controlplaneURL, "controlplane-url", c.controlplaneURL, "sandbox-controlplane base URL (env: AGENTFARM_CONTROLPLANE_URL)")
	fs.Var(secretStringFlag{target: &c.token}, "token", "Bearer `token` for sandbox-controlplane (env: AGENTFARM_TOKEN)")
	fs.StringVar(&c.kubeconfig, "kubeconfig", c.kubeconfig, "Path to kubeconfig file (env: KUBECONFIG)")
	fs.StringVar(&c.namespace, "namespace", c.namespace, "Target Kubernetes namespace")
	fs.StringVar(&c.namespace, "n", c.namespace, "Target Kubernetes namespace (shorthand)")
	fs.StringVar(&c.subject, "subject", c.subject, "OIDC subject used to derive target namespace when --namespace is omitted")
	fs.BoolVar(&c.jsonOut, "json", c.jsonOut, "Emit machine-readable JSON output")
}

func (c *commonOptions) resolveNamespace() (string, error) {
	ns := strings.TrimSpace(c.namespace)
	subj := strings.TrimSpace(c.subject)
	if ns != "" && subj != "" {
		derived := identity.NamespaceForSubject(subj)
		if ns != derived {
			return "", fmt.Errorf("--namespace %q does not match --subject %q (expected %q)", ns, subj, derived)
		}
		return ns, nil
	}
	if ns != "" {
		return ns, nil
	}
	if subj != "" {
		return identity.NamespaceForSubject(subj), nil
	}
	return "", nil
}

// Run parses CLI arguments, dispatches to the requested subcommand, and returns the process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	common := a.defaultCommonOptions()

	rootFS := flag.NewFlagSet("agent-farm", flag.ContinueOnError)
	rootFS.SetOutput(io.Discard)
	common.bindFlags(rootFS)

	if err := rootFS.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			a.printRootUsage(a.stdout())
			return ExitOK
		}
		fmt.Fprintf(a.stderr(), "error: %v\n\n", err)
		a.printRootUsage(a.stderr())
		return ExitUsage
	}

	remaining := rootFS.Args()
	if len(remaining) == 0 {
		a.printRootUsage(a.stderr())
		return ExitUsage
	}

	subcmd := remaining[0]
	subArgs := remaining[1:]

	switch subcmd {
	case "login":
		return a.runLogin(ctx, common, subArgs)
	case "create":
		return a.runCreate(ctx, common, subArgs)
	case "list":
		return a.runList(ctx, common, subArgs)
	case "connect":
		return a.runConnect(ctx, common, subArgs)
	case "why":
		return a.runWhy(ctx, common, subArgs)
	case "doctor":
		return a.runDoctor(ctx, common, subArgs)
	case "help":
		return a.runHelp(subArgs)
	default:
		fmt.Fprintf(a.stderr(), "error: unknown command %q\n\n", subcmd)
		a.printRootUsage(a.stderr())
		return ExitUsage
	}
}

func (a *App) runHelp(args []string) int {
	if len(args) == 0 {
		a.printRootUsage(a.stdout())
		return ExitOK
	}
	switch args[0] {
	case "login", "create", "list", "connect", "why", "doctor":
		return a.Run(context.Background(), []string{args[0], "--help"})
	default:
		fmt.Fprintf(a.stderr(), "error: unknown help topic %q\n\n", args[0])
		a.printRootUsage(a.stderr())
		return ExitUsage
	}
}

func (a *App) printRootUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: agent-farm [global flags] <command> [command flags]

Commands:
  login     Onboard the authenticated user via sandbox-controlplane
  create    Create a Kennel sandbox and mint a sandbox router token
  list      List Kennels in a user namespace directly from Kubernetes
  connect   Mint a sandbox or route-scoped router token for a Kennel
  why       Walk User and Kennel status conditions to diagnose root cause
  doctor    Run environment health checks (Kubernetes, User, controlplane)
  help      Show help for agent-farm or a specific command

Common Flags:
  --controlplane-url string   sandbox-controlplane URL (env: AGENTFARM_CONTROLPLANE_URL)
  --token string              Bearer token for sandbox-controlplane (env: AGENTFARM_TOKEN)
  --kubeconfig string         Path to kubeconfig (env: KUBECONFIG)
  -n, --namespace string      Target Kubernetes namespace
  --subject string            OIDC subject used to derive target namespace
  --json                      Emit JSON output

Run "agent-farm <command> --help" for command-specific flags.
`)
}

// parseInterspersed parses flags mixed before and after positional arguments using stdlib flag.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return nil, err
		}
		remaining := fs.Args()
		if len(remaining) == 0 {
			break
		}
		consumed := len(rest) - len(remaining)
		if isFlagTerminator(fs, rest, consumed) {
			positional = append(positional, remaining...)
			break
		}
		positional = append(positional, remaining[0])
		rest = remaining[1:]
	}
	return positional, nil
}

func isFlagTerminator(fs *flag.FlagSet, rest []string, consumed int) bool {
	if consumed <= 0 || rest[consumed-1] != "--" {
		return false
	}
	if consumed >= 2 {
		prev := rest[consumed-2]
		if strings.HasPrefix(prev, "-") && !strings.Contains(prev, "=") {
			name := strings.TrimLeft(prev, "-")
			if f := fs.Lookup(name); f != nil {
				if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
					return false
				}
			}
		}
	}
	return true
}

// secretStringFlag binds a sensitive string flag without exposing its current
// value via flag.Flag.DefValue or Value.String() (e.g. in fs.PrintDefaults()).
type secretStringFlag struct {
	target *string
}

func (s secretStringFlag) String() string {
	return ""
}

func (s secretStringFlag) Set(val string) error {
	*s.target = val
	return nil
}

type stringListFlag []string

func (s *stringListFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringListFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			*s = append(*s, trimmed)
		}
	}
	return nil
}

func writeJSONOutput(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func formatUnixRFC3339(ts int64) string {
	if ts <= 0 {
		return "-"
	}
	return time.Unix(ts, 0).UTC().Format(time.RFC3339)
}

func printSubcommandUsage(w io.Writer, summary string, fs *flag.FlagSet) {
	fmt.Fprintln(w, summary)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Flags:")
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(io.Discard)
}
