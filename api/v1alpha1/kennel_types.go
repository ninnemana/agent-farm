package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OperatingMode is the desired operational state of a Kennel.
// +kubebuilder:validation:Enum=Running;Suspended
type OperatingMode string

const (
	OperatingModeRunning   OperatingMode = "Running"
	OperatingModeSuspended OperatingMode = "Suspended"
)

// DeletionPolicy controls whether the Kennel is deleted at shutdownTime.
// +kubebuilder:validation:Enum=Delete;Retain
type DeletionPolicy string

const (
	DeletionPolicyDelete DeletionPolicy = "Delete"
	DeletionPolicyRetain DeletionPolicy = "Retain"
)

// FailedPodPolicy controls behavior when the backing pod fails.
// +kubebuilder:validation:Enum=Retain;Recreate
type FailedPodPolicy string

const (
	FailedPodPolicyRetain   FailedPodPolicy = "Retain"
	FailedPodPolicyRecreate FailedPodPolicy = "Recreate"
)

// CredentialsBackend is the advisory credential backend.
// +kubebuilder:validation:Enum=secret-manager
type CredentialsBackend string

const (
	CredentialsBackendSecretManager CredentialsBackend = "secret-manager"
)

// CredentialsSpec configures MCP credentials for a Kennel.
type CredentialsSpec struct {
	// Backend is advisory; the per-user SecretStore backend wins.
	// +kubebuilder:default=secret-manager
	// +optional
	Backend CredentialsBackend `json:"backend,omitempty"`

	// BackendPath is derived by the controller from the User and namespace.
	// +optional
	BackendPath string `json:"backendPath,omitempty"`

	// SecretRef names the UserCredentials Secret.
	// +kubebuilder:default=user-credentials
	// +optional
	SecretRef string `json:"secretRef,omitempty"`

	// MCPServerNames lists the MCP servers to load.
	// +optional
	MCPServerNames []string `json:"mcpServerNames,omitempty"`
}

// GatewayMCPSpec configures gateway MCP servers.
type GatewayMCPSpec struct {
	// Servers lists the gateway MCP servers to load.
	// +optional
	Servers []string `json:"servers,omitempty"`
}

// OverridesSpec overrides SandboxTemplate fields.
type OverridesSpec struct {
	// Image overrides the template image.
	// +optional
	Image *string `json:"image,omitempty"`

	// Command overrides the container command.
	// +optional
	Command []string `json:"command,omitempty"`

	// Args overrides the container args.
	// +optional
	Args []string `json:"args,omitempty"`

	// Env adds or overrides environment variables.
	// +optional
	Env map[string]string `json:"env,omitempty"`

	// Ports overrides the container ports.
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:Minimum=1
	// +kubebuilder:validation:items:Maximum=65535
	// +optional
	Ports []int32 `json:"ports,omitempty"`

	// Resources overrides the container resources.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// Workspace overrides the workspace size.
	// +optional
	Workspace *resource.Quantity `json:"workspace,omitempty"`

	// ShmSize overrides the shared-memory size.
	// +optional
	ShmSize *resource.Quantity `json:"shmSize,omitempty"`
}

// KennelSpec defines the desired state of Kennel.
type KennelSpec struct {
	// Profile names an existing SandboxTemplate.
	Profile string `json:"profile"`

	// Owner is the Okta subject that owns the Kennel.
	Owner string `json:"owner"`

	// RequestID is propagated as an annotation.
	// +optional
	RequestID string `json:"requestID,omitempty"`

	// DisplayName is a human-friendly name.
	// +optional
	DisplayName string `json:"displayName,omitempty"`

	// RepoURL is the Git repository URL.
	// +optional
	RepoURL string `json:"repoURL,omitempty"`

	// GitRef is the branch or tag.
	// +optional
	GitRef string `json:"gitRef,omitempty"`

	// Credentials configures MCP credentials. When absent, the operator skips
	// the ExternalSecret and the CredentialsSynced gate.
	// +optional
	Credentials *CredentialsSpec `json:"credentials,omitempty"`

	// GatewayMCP configures gateway MCP servers.
	// +optional
	GatewayMCP GatewayMCPSpec `json:"gatewayMCP,omitempty"`

	// Presets lists preset IDs.
	// +optional
	Presets []string `json:"presets,omitempty"`

	// Overrides overrides SandboxTemplate fields.
	// +optional
	Overrides OverridesSpec `json:"overrides,omitempty"`

	// OperatingMode is the desired operational state.
	// +kubebuilder:default=Running
	// +optional
	OperatingMode OperatingMode `json:"operatingMode,omitempty"`

	// ShutdownTime is when the Kennel expires. The controller defaults it to
	// now + 14 days. The Phase 3 webhook will require a future value on create
	// and allow a past value on update to force expiry.
	// +kubebuilder:validation:Format="date-time"
	// +optional
	ShutdownTime *metav1.Time `json:"shutdownTime,omitempty"`

	// DeletionPolicy controls deletion at shutdownTime.
	// +kubebuilder:default=Delete
	// +optional
	DeletionPolicy DeletionPolicy `json:"deletionPolicy,omitempty"`

	// FailedPodPolicy controls behavior when the pod fails.
	// +kubebuilder:default=Recreate
	// +optional
	FailedPodPolicy FailedPodPolicy `json:"failedPodPolicy,omitempty"`
}

// KennelPhase is the observed phase of a Kennel.
// +kubebuilder:validation:Enum=Pending;Provisioning;Ready;Suspended;Failed;Deleting
type KennelPhase string

const (
	KennelPhasePending      KennelPhase = "Pending"
	KennelPhaseProvisioning KennelPhase = "Provisioning"
	KennelPhaseReady        KennelPhase = "Ready"
	KennelPhaseSuspended    KennelPhase = "Suspended"
	KennelPhaseFailed       KennelPhase = "Failed"
	KennelPhaseDeleting     KennelPhase = "Deleting"
)

// KennelStatus defines the observed state of Kennel.
type KennelStatus struct {
	// Phase is the observed phase.
	// +optional
	Phase KennelPhase `json:"phase,omitempty"`

	// Conditions describe the current state.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// SandboxRef points at the upstream Sandbox.
	// +optional
	SandboxRef *corev1.LocalObjectReference `json:"sandboxRef,omitempty"`

	// CredentialsSecretRef points at the synced credentials Secret.
	// +optional
	CredentialsSecretRef *corev1.LocalObjectReference `json:"credentialsSecretRef,omitempty"`

	// GatewayKeySecretRef points at the gateway-key Secret.
	// +optional
	GatewayKeySecretRef *corev1.LocalObjectReference `json:"gatewayKeySecretRef,omitempty"`

	// GatewayKeyConfigMapRef points at the llm hash ConfigMap.
	// +optional
	GatewayKeyConfigMapRef *corev1.LocalObjectReference `json:"gatewayKeyConfigMapRef,omitempty"`

	// PresetsConfigMapRef points at the presets ConfigMap.
	// +optional
	PresetsConfigMapRef *corev1.LocalObjectReference `json:"presetsConfigMapRef,omitempty"`

	// ExpiresAt is the effective shutdown time.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`

	// APIURL is the sandbox base URL without a token.
	// +optional
	APIURL string `json:"apiURL,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=kennel
// +kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// Kennel is the Schema for the kennels API.
type Kennel struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the desired state of Kennel.
	// +required
	Spec   KennelSpec   `json:"spec"`
	Status KennelStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// KennelList contains a list of Kennel.
type KennelList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Kennel `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Kennel{}, &KennelList{})
}
