package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agent-farm/agent-farm/internal/controlplane"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	authorizationv1client "k8s.io/client-go/kubernetes/typed/authorization/v1"
)

// ResourceAttributes describes a Kubernetes RBAC authorization target for Authorizer.
type ResourceAttributes struct {
	Namespace string
	Group     string
	Resource  string
	Verb      string
	Name      string
}

// Authorizer checks whether an authenticated Caller is permitted to perform an action on a resource.
type Authorizer interface {
	Authorize(ctx context.Context, caller controlplane.Caller, attrs ResourceAttributes) error
}

// SARAuthorizer authorizes control-plane callers via Kubernetes SubjectAccessReview.
type SARAuthorizer struct {
	client authorizationv1client.SubjectAccessReviewInterface
}

// NewSARAuthorizer constructs a fail-closed Kubernetes SubjectAccessReview authorizer.
func NewSARAuthorizer(sarClient authorizationv1client.SubjectAccessReviewInterface) (*SARAuthorizer, error) {
	if sarClient == nil {
		return nil, errors.New("sar: SubjectAccessReview client must not be nil")
	}
	return &SARAuthorizer{client: sarClient}, nil
}

// Authorize submits a SubjectAccessReview for caller and attrs, failing closed on any error or denial.
func (a *SARAuthorizer) Authorize(ctx context.Context, caller controlplane.Caller, attrs ResourceAttributes) error {
	if a == nil || a.client == nil {
		return errors.New("sar: authorizer is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return errors.New("sar: caller subject is required")
	}
	if strings.TrimSpace(attrs.Verb) == "" || strings.TrimSpace(attrs.Resource) == "" {
		return errors.New("sar: resource verb and resource are required")
	}

	sar := &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   caller.Subject,
			Groups: append([]string(nil), caller.Groups...),
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: attrs.Namespace,
				Verb:      attrs.Verb,
				Group:     attrs.Group,
				Resource:  attrs.Resource,
				Name:      attrs.Name,
			},
		},
	}

	resp, err := a.client.Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("sar: create SubjectAccessReview: %w", err)
	}
	if resp == nil {
		return errors.New("sar: empty SubjectAccessReview response")
	}
	if !resp.Status.Denied && !resp.Status.Allowed {
		if evalErr := strings.TrimSpace(resp.Status.EvaluationError); evalErr != "" {
			return fmt.Errorf("auth: subject access review evaluation error: %s", evalErr)
		}
	}
	if resp.Status.Denied || !resp.Status.Allowed {
		reason := strings.TrimSpace(resp.Status.Reason)
		if reason == "" {
			reason = "subject access review denied"
		}
		return fmt.Errorf("%w: %s", controlplane.ErrPermissionDenied, reason)
	}
	return nil
}
