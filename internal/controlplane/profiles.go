package controlplane

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// TemplateNamespace holds curated SandboxTemplate profiles, matching internal/controller.
	TemplateNamespace = "templates"

	profileDescriptionAnnotation = "agentfarm.dev/description"
	defaultProfileCPU            = "4"
	defaultProfileMemory         = "8Gi"
	defaultProfilePort           = int32(7681)
)

// ProfileSummary describes a curated SandboxTemplate profile exposed to UI/CLI clients.
type ProfileSummary struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	DefaultCPU    string `json:"defaultCpu"`
	DefaultMemory string `json:"defaultMemory"`
	DefaultPort   int32  `json:"defaultPort"`
}

// ListProfiles lists SandboxTemplates in TemplateNamespace that satisfy the admission
// webhook runtime contract (gvisor or kata runtime class and at least one container).
func (s *Service) ListProfiles(ctx context.Context) ([]ProfileSummary, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}

	var list extensionsv1beta1.SandboxTemplateList
	if err := s.Client.List(ctx, &list, client.InNamespace(TemplateNamespace)); err != nil {
		return nil, fmt.Errorf("controlplane: list sandbox templates: %w", err)
	}

	profiles := make([]ProfileSummary, 0, len(list.Items))
	for i := range list.Items {
		tmpl := &list.Items[i]
		podSpec := tmpl.Spec.SandboxBlueprint.PodTemplate.Spec
		if !validProfileRuntime(podSpec.RuntimeClassName) || len(podSpec.Containers) == 0 {
			continue
		}

		c := podSpec.Containers[0]
		cpu := resourceOrDefault(c.Resources, corev1.ResourceCPU, defaultProfileCPU)
		mem := resourceOrDefault(c.Resources, corev1.ResourceMemory, defaultProfileMemory)
		port := defaultProfilePort
		if len(c.Ports) > 0 && c.Ports[0].ContainerPort > 0 {
			port = c.Ports[0].ContainerPort
		}

		profiles = append(profiles, ProfileSummary{
			Name:          tmpl.Name,
			Description:   tmpl.Annotations[profileDescriptionAnnotation],
			DefaultCPU:    cpu,
			DefaultMemory: mem,
			DefaultPort:   port,
		})
	}

	slices.SortFunc(profiles, func(a, b ProfileSummary) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return profiles, nil
}

func validProfileRuntime(runtimeClassName *string) bool {
	if runtimeClassName == nil {
		return false
	}
	return *runtimeClassName == "gvisor" || *runtimeClassName == "kata"
}

func resourceOrDefault(reqs corev1.ResourceRequirements, name corev1.ResourceName, fallback string) string {
	if q, ok := reqs.Limits[name]; ok && !q.IsZero() {
		return q.String()
	}
	if q, ok := reqs.Requests[name]; ok && !q.IsZero() {
		return q.String()
	}
	return fallback
}
