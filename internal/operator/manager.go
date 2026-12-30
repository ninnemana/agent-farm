package operator

import (
	"fmt"
	"strings"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/controller"
	kennelwebhook "github.com/agent-farm/agent-farm/internal/webhook/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

type Options struct {
	LeaderElect                 bool
	HealthProbeBindAddress      string
	MetricsBindAddress          string
	Webhook                     *webhook.Options
	AllowedImagePrefixes        []string
	GatewayMCPRoles             map[string][]string
	OperatorUsername            string
	CiliumEgressHosts           []string
	EnableESO                   bool
	EnableProvisioning          bool
	EnableTenantRBAC            bool
	EnableInternalNetworkPolicy bool
	LLMNamespace                string
	Presets                     controller.PresetsStore
	controllerOptions           config.Controller
}

func NewManager(cfg *rest.Config, options Options) (ctrl.Manager, error) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, networkingv1.AddToScheme, rbacv1.AddToScheme, agentfarmv1alpha1.AddToScheme, sandboxv1beta1.AddToScheme, extensionsv1beta1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			return nil, fmt.Errorf("register operator API types: %w", err)
		}
	}
	var webhookServer webhook.Server
	if options.Webhook != nil {
		if len(options.AllowedImagePrefixes) == 0 {
			return nil, fmt.Errorf("admission requires at least one allowed image prefix")
		}
		for _, prefix := range options.AllowedImagePrefixes {
			if len(prefix) <= 1 || !strings.HasSuffix(prefix, "/") || strings.ContainsAny(prefix, " \t\r\n") {
				return nil, fmt.Errorf("allowed image prefixes must end in / and contain no whitespace")
			}
		}
		webhookServer = webhook.NewServer(*options.Webhook)
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		WebhookServer:          webhookServer,
		Controller:             options.controllerOptions,
		Scheme:                 scheme,
		LeaderElection:         options.LeaderElect,
		LeaderElectionID:       "kennel-operator.control-plane.agentfarm.dev",
		HealthProbeBindAddress: options.HealthProbeBindAddress,
		Metrics:                metricsserver.Options{BindAddress: options.MetricsBindAddress},
		Cache: cache.Options{
			ReaderFailOnMissingInformer: true,
			ByObject: map[client.Object]cache.ByObject{
				&extensionsv1beta1.SandboxTemplate{}: {Namespaces: map[string]cache.Config{controller.TemplateNamespace: {}}},
			},
		},
		Client: client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}, &corev1.ConfigMap{}}}},
	})
	if err != nil {
		return nil, fmt.Errorf("create operator manager: %w", err)
	}
	userController := &controller.UserReconciler{
		Client:                      mgr.GetClient(),
		EnableESO:                   options.EnableESO,
		EnableTenantRBAC:            options.EnableTenantRBAC,
		EnableInternalNetworkPolicy: options.EnableInternalNetworkPolicy,
		LLMNamespace:                options.LLMNamespace,
	}
	if options.CiliumEgressHosts != nil {
		userController.CiliumEgress, err = controller.NewCiliumEgress(options.CiliumEgressHosts)
		if err != nil {
			return nil, fmt.Errorf("configure Cilium egress: %w", err)
		}
	}
	if err := userController.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("register User controller: %w", err)
	}
	kennelController := &controller.KennelReconciler{
		Client:                  mgr.GetClient(),
		EnableESO:               options.EnableESO,
		EnableProvisioning:      options.EnableProvisioning,
		EnableCiliumEgressLabel: options.CiliumEgressHosts != nil,
		LLMNamespace:            options.LLMNamespace,
		Presets:                 options.Presets,
	}
	if err := kennelController.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("register Kennel controller: %w", err)
	}
	if err := mgr.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return nil, fmt.Errorf("register liveness check: %w", err)
	}
	if err := mgr.AddReadyzCheck("ping", healthz.Ping); err != nil {
		return nil, fmt.Errorf("register readiness check: %w", err)
	}
	if webhookServer != nil {
		decoder := admission.NewDecoder(scheme)
		server := mgr.GetWebhookServer()
		server.Register(kennelwebhook.SecurityPath, &admission.Webhook{Handler: kennelwebhook.Security{
			Reader: mgr.GetAPIReader(), Decoder: decoder, AllowedImagePrefixes: options.AllowedImagePrefixes, GatewayMCPRoles: options.GatewayMCPRoles, OperatorUsername: options.OperatorUsername,
		}})
		server.Register(kennelwebhook.AdvisoryPath, &admission.Webhook{Handler: kennelwebhook.Advisory{Decoder: decoder}})
		if err := mgr.AddReadyzCheck("webhook", server.StartedChecker()); err != nil {
			return nil, fmt.Errorf("register webhook readiness check: %w", err)
		}
	}
	return mgr, nil
}
