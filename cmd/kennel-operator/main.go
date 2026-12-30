package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/agent-farm/agent-farm/internal/operator"
	"github.com/agent-farm/agent-farm/internal/presets"
	_ "github.com/jackc/pgx/v5/stdlib"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
)

func main() {
	var options operator.Options
	flag.BoolVar(&options.LeaderElect, "leader-elect", false, "Use a Kubernetes Lease to elect one active reconciler")
	flag.StringVar(&options.HealthProbeBindAddress, "health-probe-bind-address", ":8081", "Address for /healthz and /readyz")
	flag.StringVar(&options.MetricsBindAddress, "metrics-bind-address", "0", "Metrics listener address (0 disables it)")
	egressHosts := flag.String("cilium-egress-hosts", "", "Enable Cilium HTTPS egress for exact hostnames (comma-separated)")
	flag.BoolVar(&options.EnableESO, "enable-eso", false, "Enable External Secrets Operator SecretStore and ExternalSecret reconciliation")
	flag.BoolVar(&options.EnableProvisioning, "enable-provisioning", false, "Enable upstream Sandbox provisioning from SandboxTemplates")
	flag.BoolVar(&options.EnableTenantRBAC, "enable-tenant-rbac", false, "Create tenant and team-lead Roles/RoleBindings in user namespaces")
	flag.BoolVar(&options.EnableInternalNetworkPolicy, "enable-internal-network-policy", false, "Allow router ingress, DNS, and LLM gateway egress in user namespaces")
	flag.StringVar(&options.LLMNamespace, "llm-namespace", "", "Namespace for agentgateway key hash ConfigMaps (defaults to llm)")
	presetsDBURLFile := flag.String("presets-db-url-file", "", "Path to Secret-mounted file containing the read-only Postgres connection URL (falls back to AGENTFARM_DB_URL)")
	presetsDBDriver := flag.String("presets-db-driver", "pgx", "SQL driver name for the read-only presets database")
	certDir := flag.String("webhook-cert-dir", "", "Enable admission using tls.crt and tls.key from this directory")
	logging := zap.Options{}
	logging.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&logging)))
	logger := ctrl.Log.WithName("setup")
	if *egressHosts != "" {
		options.CiliumEgressHosts = strings.Split(*egressHosts, ",")
	}
	if *certDir != "" {
		options.Webhook = &webhook.Options{CertDir: *certDir}
		for _, prefix := range strings.Split(os.Getenv("AGENTFARM_ALLOWED_IMAGE_PREFIXES"), ",") {
			if prefix = strings.TrimSpace(prefix); prefix != "" {
				options.AllowedImagePrefixes = append(options.AllowedImagePrefixes, prefix)
			}
		}
		if rawRoles := strings.TrimSpace(os.Getenv("AGENTFARM_GATEWAY_MCP_ROLES")); rawRoles != "" {
			if err := json.Unmarshal([]byte(rawRoles), &options.GatewayMCPRoles); err != nil {
				logger.Error(err, "Parse AGENTFARM_GATEWAY_MCP_ROLES")
				os.Exit(1)
			}
		}
		if opUser := strings.TrimSpace(os.Getenv("AGENTFARM_OPERATOR_USERNAME")); opUser != "" {
			options.OperatorUsername = opUser
		} else if ns, sa := strings.TrimSpace(os.Getenv("POD_NAMESPACE")), strings.TrimSpace(os.Getenv("POD_SERVICE_ACCOUNT")); ns != "" && sa != "" {
			options.OperatorUsername = fmt.Sprintf("system:serviceaccount:%s:%s", ns, sa)
		} else {
			logger.Info("WARNING: admission webhook enabled without AGENTFARM_OPERATOR_USERNAME or POD_NAMESPACE/POD_SERVICE_ACCOUNT; operator finalizer patches will be denied by the security webhook")
		}
	}

	store, err := openPresetsStore(*presetsDBDriver, *presetsDBURLFile)
	if err != nil {
		logger.Error(err, "Configure presets database")
		os.Exit(1)
	}
	if store != nil {
		defer func() {
			if err := store.Close(); err != nil {
				logger.Error(err, "Close presets database")
			}
		}()
		options.Presets = store
	}

	cfg, err := ctrl.GetConfig()
	if err != nil {
		logger.Error(err, "Load Kubernetes configuration")
		os.Exit(1)
	}
	mgr, err := operator.NewManager(cfg, options)
	if err != nil {
		logger.Error(err, "Initialize operator")
		os.Exit(1)
	}
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		logger.Error(err, "Run operator")
		os.Exit(1)
	}
}

func openPresetsStore(driverName, urlFile string) (*presets.PostgresStore, error) {
	dbURL, err := presets.LoadDBURLFromFileOrEnv(urlFile)
	if err != nil {
		if errors.Is(err, presets.ErrDBURLNotConfigured) {
			return nil, nil
		}
		return nil, fmt.Errorf("load presets database URL: %w", err)
	}
	store, err := presets.OpenReadOnly(driverName, dbURL)
	if err != nil {
		return nil, fmt.Errorf("open presets database: %w", err)
	}
	return store, nil
}
