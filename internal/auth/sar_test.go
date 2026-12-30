package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agent-farm/agent-farm/internal/controlplane"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestNewSARAuthorizer_RejectsNilClient(t *testing.T) {
	if _, err := NewSARAuthorizer(nil); err == nil {
		t.Fatal("expected error for nil SubjectAccessReviewInterface")
	}
}

func TestSARAuthorizer_Authorize(t *testing.T) {
	caller := controlplane.Caller{
		Subject: "okta|alice",
		Email:   "alice@example.com",
		Groups:  []string{"devs", "platform"},
	}
	attrs := ResourceAttributes{
		Namespace: "af-u-alice",
		Group:     "control-plane.agentfarm.dev",
		Resource:  "kennels",
		Verb:      "create",
		Name:      "box-1",
	}

	t.Run("allowed sends exact User, Groups, and ResourceAttributes", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		var gotSpec authorizationv1.SubjectAccessReviewSpec
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			createAction := action.(k8stesting.CreateAction)
			sar := createAction.GetObject().(*authorizationv1.SubjectAccessReview)
			gotSpec = sar.Spec
			resp := sar.DeepCopy()
			resp.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: true}
			return true, resp, nil
		})

		authorizer, err := NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())
		if err != nil {
			t.Fatalf("NewSARAuthorizer: %v", err)
		}
		if err := authorizer.Authorize(context.Background(), caller, attrs); err != nil {
			t.Fatalf("Authorize: %v", err)
		}

		if gotSpec.User != caller.Subject {
			t.Errorf("SAR User = %q, want %q", gotSpec.User, caller.Subject)
		}
		if len(gotSpec.Groups) != 2 || gotSpec.Groups[0] != "devs" || gotSpec.Groups[1] != "platform" {
			t.Errorf("SAR Groups = %v, want %v", gotSpec.Groups, caller.Groups)
		}
		if gotSpec.ResourceAttributes == nil {
			t.Fatal("SAR ResourceAttributes is nil")
		}
		ra := gotSpec.ResourceAttributes
		if ra.Namespace != attrs.Namespace || ra.Group != attrs.Group || ra.Resource != attrs.Resource || ra.Verb != attrs.Verb || ra.Name != attrs.Name {
			t.Errorf("SAR ResourceAttributes = %+v, want %+v", ra, attrs)
		}
	})

	t.Run("not allowed returns ErrPermissionDenied", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
			sar.Status = authorizationv1.SubjectAccessReviewStatus{
				Allowed: false,
				Reason:  "RBAC: access denied",
			}
			return true, sar, nil
		})

		authorizer, _ := NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())
		err := authorizer.Authorize(context.Background(), caller, attrs)
		if !errors.Is(err, controlplane.ErrPermissionDenied) {
			t.Fatalf("err = %v, want ErrPermissionDenied", err)
		}
		if !strings.Contains(err.Error(), "RBAC: access denied") {
			t.Fatalf("err = %q, expected reason", err.Error())
		}
	})

	t.Run("explicitly denied fails closed even if Allowed is true", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
			sar.Status = authorizationv1.SubjectAccessReviewStatus{
				Allowed: true,
				Denied:  true,
				Reason:  "explicit deny policy",
			}
			return true, sar, nil
		})

		authorizer, _ := NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())
		err := authorizer.Authorize(context.Background(), caller, attrs)
		if !errors.Is(err, controlplane.ErrPermissionDenied) {
			t.Fatalf("err = %v, want ErrPermissionDenied", err)
		}
	})

	t.Run("evaluation error without Denied returns internal non-permission error", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
			sar.Status = authorizationv1.SubjectAccessReviewStatus{
				Allowed:         false,
				Denied:          false,
				Reason:          "",
				EvaluationError: "webhook timeout contacting opa.internal:8443",
			}
			return true, sar, nil
		})

		authorizer, _ := NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())
		err := authorizer.Authorize(context.Background(), caller, attrs)
		if err == nil {
			t.Fatal("expected error for EvaluationError response")
		}
		if errors.Is(err, controlplane.ErrPermissionDenied) {
			t.Fatalf("err = %v, must NOT wrap ErrPermissionDenied", err)
		}
		if !strings.Contains(err.Error(), "webhook timeout contacting opa.internal:8443") {
			t.Fatalf("err = %q, expected evaluation error details for server-side logging", err.Error())
		}
	})

	t.Run("denied with empty Reason and EvaluationError does not leak EvaluationError", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
			sar.Status = authorizationv1.SubjectAccessReviewStatus{
				Allowed:         false,
				Denied:          true,
				Reason:          "",
				EvaluationError: "secret-internal",
			}
			return true, sar, nil
		})

		authorizer, _ := NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())
		err := authorizer.Authorize(context.Background(), caller, attrs)
		if !errors.Is(err, controlplane.ErrPermissionDenied) {
			t.Fatalf("err = %v, want ErrPermissionDenied", err)
		}
		if strings.Contains(err.Error(), "secret-internal") {
			t.Fatalf("err = %q, must NOT leak EvaluationError", err.Error())
		}
		if !strings.Contains(err.Error(), "subject access review denied") {
			t.Fatalf("err = %q, expected generic denial reason", err.Error())
		}
	})

	t.Run("API error fails closed", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		apiErr := errors.New("apiserver unavailable")
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apiErr
		})

		authorizer, _ := NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())
		err := authorizer.Authorize(context.Background(), caller, attrs)
		if err == nil || !errors.Is(err, apiErr) {
			t.Fatalf("err = %v, want wrapped %v", err, apiErr)
		}
	})

	t.Run("rejects empty subject, verb, or resource without calling API", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		called := false
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			called = true
			return true, nil, nil
		})
		authorizer, _ := NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())

		badCases := []struct {
			name   string
			caller controlplane.Caller
			attrs  ResourceAttributes
		}{
			{name: "empty subject", caller: controlplane.Caller{Subject: "   "}, attrs: attrs},
			{name: "empty verb", caller: caller, attrs: ResourceAttributes{Namespace: "ns", Resource: "kennels"}},
			{name: "empty resource", caller: caller, attrs: ResourceAttributes{Namespace: "ns", Verb: "get"}},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				if err := authorizer.Authorize(context.Background(), tc.caller, tc.attrs); err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
			})
		}
		if called {
			t.Fatal("SAR API should not be called for invalid inputs")
		}
	})
}
