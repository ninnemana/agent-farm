package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// RequestIDAnnotationKey holds a correlation requestID on Kubernetes objects and Events.
	RequestIDAnnotationKey = "agentfarm.dev/request-id"

	maxRequestIDLength       = 128
	maxReconcileEventsLimit  = 50
	defaultNamespaceQuotaMax = 5
	kennelCountResourceName  = corev1.ResourceName("count/kennels.control-plane.agentfarm.dev")
	redactedPlaceholder      = "[REDACTED]"
	otelRequestIDPlaceholder = "{requestID}"
)

var (
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

	secretRedactionPatterns = []struct {
		re          *regexp.Regexp
		replacement string
	}{
		{
			re:          regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]+`),
			replacement: "Bearer " + redactedPlaceholder,
		},
		{
			re:          regexp.MustCompile(`\baf_k_[A-Za-z0-9_-]+\b`),
			replacement: redactedPlaceholder,
		},
		{
			re:          regexp.MustCompile(`\bagw_sk_[A-Za-z0-9_-]+\b`),
			replacement: redactedPlaceholder,
		},
		{
			re:          regexp.MustCompile(`\bv2\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`),
			replacement: redactedPlaceholder,
		},
		{
			re:          regexp.MustCompile(`(?i)(postgres(?:ql)?://[^/\s:@]+):[^@\s]+@`),
			replacement: "${1}:" + redactedPlaceholder + "@",
		},
		{
			re:          regexp.MustCompile(`(?i)(["']?\b(?:password|passwd|secret|client_secret|api_key|apikey|token|dsn|agentfarm_session)\b["']?\s*[=:]\s*)"(?:\\.|[^"\\])*"`),
			replacement: `${1}"` + redactedPlaceholder + `"`,
		},
		{
			re:          regexp.MustCompile(`(?i)(["']?\b(?:password|passwd|secret|client_secret|api_key|apikey|token|dsn|agentfarm_session)\b["']?\s*[=:]\s*)'(?:\\.|[^'\\])*'`),
			replacement: `${1}'` + redactedPlaceholder + `'`,
		},
		{
			re:          regexp.MustCompile(`(?i)(["']?\b(?:password|passwd|secret|client_secret|api_key|apikey|token|dsn|agentfarm_session)\b["']?\s*[=:]\s*)[^\s,;"'}\]]+`),
			replacement: "${1}" + redactedPlaceholder,
		},
	}

	trackedDependencies = []string{
		"CredentialsSynced",
		"GatewayKeyReady",
		"PresetsReady",
	}
)

// QuotaSummary reports active, terminating, used, and configured Kennel quota slots.
type QuotaSummary struct {
	Used        int `json:"used"`
	Active      int `json:"active"`
	Terminating int `json:"terminating"`
	Limit       int `json:"limit"`
}

// StuckDependencySummary reports how many Kennels have a dependency condition in False or Unknown state.
type StuckDependencySummary struct {
	Dependency string `json:"dependency"`
	Count      int    `json:"count"`
}

// ReconcileEvent represents a redacted reconciliation condition transition or Kubernetes Event.
type ReconcileEvent struct {
	Timestamp   string `json:"timestamp"`
	Namespace   string `json:"namespace"`
	SandboxName string `json:"sandboxName"`
	Reason      string `json:"reason"`
	Message     string `json:"message"`
	RequestID   string `json:"requestID,omitempty"`
	Source      string `json:"source"`
}

// ActivitySummaryResponse aggregates real quota usage, stuck dependencies, and recent events.
type ActivitySummaryResponse struct {
	Scope             string                   `json:"scope"`
	Quota             QuotaSummary             `json:"quota"`
	StuckDependencies []StuckDependencySummary `json:"stuckDependencies"`
	Events            []ReconcileEvent         `json:"events"`
	GeneratedAt       string                   `json:"generatedAt"`
}

// RequestLookupResponse returns events correlated to requestID and an optional external OTel trace URL.
type RequestLookupResponse struct {
	RequestID    string           `json:"requestID"`
	OTelTraceURL string           `json:"otelTraceURL,omitempty"`
	Events       []ReconcileEvent `json:"events"`
}

// RedactSensitiveMessage strips bearer tokens, API/gateway keys, Scoped-Token v2, DSN passwords,
// session cookies, and quoted/JSON/unquoted secret key-value pairs before surfacing messages.
func RedactSensitiveMessage(msg string) string {
	out := msg
	for _, rule := range secretRedactionPatterns {
		out = rule.re.ReplaceAllString(out, rule.replacement)
	}
	return out
}

func validateRequestID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > maxRequestIDLength || !requestIDPattern.MatchString(id) {
		return "", fmt.Errorf("%w: requestID must match ^[A-Za-z0-9._:-]+$ and be at most %d characters", ErrInvalidArgument, maxRequestIDLength)
	}
	return id, nil
}

func extractRequestIDFromMeta(annotations, labels map[string]string) string {
	if v := strings.TrimSpace(annotations[RequestIDAnnotationKey]); v != "" {
		return v
	}
	if v := strings.TrimSpace(labels[RequestIDAnnotationKey]); v != "" {
		return v
	}
	return ""
}

func kennelRequestID(k *agentfarmv1alpha1.Kennel) string {
	if v := strings.TrimSpace(k.Spec.RequestID); v != "" {
		return v
	}
	return extractRequestIDFromMeta(k.Annotations, k.Labels)
}

func eventTimestamp(ev *corev1.Event) time.Time {
	switch {
	case !ev.LastTimestamp.IsZero():
		return ev.LastTimestamp.UTC()
	case !ev.EventTime.IsZero():
		return ev.EventTime.UTC()
	case !ev.FirstTimestamp.IsZero():
		return ev.FirstTimestamp.UTC()
	case !ev.CreationTimestamp.IsZero():
		return ev.CreationTimestamp.UTC()
	default:
		return time.Time{}
	}
}

func buildOTelTraceURL(template, requestID string) string {
	tmpl := strings.TrimSpace(template)
	if tmpl == "" {
		return ""
	}
	escaped := url.QueryEscape(requestID)
	var candidate string
	if strings.Contains(tmpl, otelRequestIDPlaceholder) {
		candidate = strings.ReplaceAll(tmpl, otelRequestIDPlaceholder, escaped)
	} else {
		candidate = tmpl + escaped
	}
	parsed, err := url.Parse(candidate)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return ""
	}
	return parsed.String()
}

func (s *Service) listVisibleKennelsAndEvents(ctx context.Context, caller Caller) (string, []agentfarmv1alpha1.Kennel, []corev1.Event, int, error) {
	isAdmin := s.IsAdmin(caller)
	var (
		scope     = "namespace"
		listOpts  []client.ListOption
		quotaOpts []client.ListOption
	)
	if isAdmin {
		scope = "cluster"
	} else {
		ns := identity.NamespaceForSubject(caller.Subject)
		listOpts = append(listOpts, client.InNamespace(ns))
		quotaOpts = append(quotaOpts, client.InNamespace(ns))
	}

	var kennelList agentfarmv1alpha1.KennelList
	if err := s.Client.List(ctx, &kennelList, listOpts...); err != nil {
		return "", nil, nil, 0, fmt.Errorf("controlplane: list kennels for health summary: %w", err)
	}

	kennels := make([]agentfarmv1alpha1.Kennel, 0, len(kennelList.Items))
	for i := range kennelList.Items {
		k := kennelList.Items[i]
		if !isAdmin && k.Spec.Owner != caller.Subject {
			continue
		}
		kennels = append(kennels, k)
	}

	var eventList corev1.EventList
	if err := s.Client.List(ctx, &eventList, listOpts...); err != nil {
		return "", nil, nil, 0, fmt.Errorf("controlplane: list events for health summary: %w", err)
	}

	quotaLimit := 0
	var rqList corev1.ResourceQuotaList
	if err := s.Client.List(ctx, &rqList, quotaOpts...); err == nil {
		for i := range rqList.Items {
			if q, ok := rqList.Items[i].Spec.Hard[kennelCountResourceName]; ok {
				quotaLimit += int(q.Value())
			}
		}
	}
	if quotaLimit == 0 && !isAdmin {
		quotaLimit = defaultNamespaceQuotaMax
	}

	return scope, kennels, eventList.Items, quotaLimit, nil
}

func collectReconcileEvents(kennels []agentfarmv1alpha1.Kennel, k8sEvents []corev1.Event) []ReconcileEvent {
	reqByKennel := make(map[string]string, len(kennels))
	events := make([]ReconcileEvent, 0, len(kennels)*2+len(k8sEvents))

	for i := range kennels {
		k := &kennels[i]
		reqID := kennelRequestID(k)
		if reqID != "" {
			reqByKennel[k.Namespace+"/"+k.Name] = reqID
		}
		for _, cond := range k.Status.Conditions {
			if cond.Status == "True" && cond.Type != "Ready" {
				continue
			}
			ts := ""
			if !cond.LastTransitionTime.IsZero() {
				ts = cond.LastTransitionTime.UTC().Format(time.RFC3339)
			}
			reason := cond.Reason
			if reason == "" {
				reason = cond.Type
			}
			msg := cond.Message
			if msg == "" {
				msg = fmt.Sprintf("condition %s=%s (%s)", cond.Type, cond.Status, reason)
			}
			events = append(events, ReconcileEvent{
				Timestamp:   ts,
				Namespace:   k.Namespace,
				SandboxName: k.Name,
				Reason:      reason,
				Message:     RedactSensitiveMessage(msg),
				RequestID:   reqID,
				Source:      "condition:" + cond.Type,
			})
		}
	}

	for i := range k8sEvents {
		ev := &k8sEvents[i]
		reqID := extractRequestIDFromMeta(ev.Annotations, ev.Labels)
		sandboxName := ev.InvolvedObject.Name
		if reqID == "" && sandboxName != "" {
			reqID = reqByKennel[ev.Namespace+"/"+sandboxName]
		}
		ts := ""
		if t := eventTimestamp(ev); !t.IsZero() {
			ts = t.Format(time.RFC3339)
		}
		source := ev.Source.Component
		if source == "" {
			source = ev.ReportingController
		}
		if source == "" {
			source = "kubernetes-event"
		}
		events = append(events, ReconcileEvent{
			Timestamp:   ts,
			Namespace:   ev.Namespace,
			SandboxName: sandboxName,
			Reason:      ev.Reason,
			Message:     RedactSensitiveMessage(ev.Message),
			RequestID:   reqID,
			Source:      source,
		})
	}

	sort.Slice(events, func(i, j int) bool {
		if events[i].Timestamp != events[j].Timestamp {
			return events[i].Timestamp > events[j].Timestamp
		}
		if events[i].Namespace != events[j].Namespace {
			return events[i].Namespace < events[j].Namespace
		}
		if events[i].SandboxName != events[j].SandboxName {
			return events[i].SandboxName < events[j].SandboxName
		}
		return events[i].Reason < events[j].Reason
	})
	return events
}

// GetActivitySummary returns real quota usage, stuck dependency counts, and recent redacted events
// scoped to the caller's namespace (or cluster-wide for platform admins).
func (s *Service) GetActivitySummary(ctx context.Context, caller Caller) (*ActivitySummaryResponse, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}

	scope, kennels, k8sEvents, quotaLimit, err := s.listVisibleKennelsAndEvents(ctx, caller)
	if err != nil {
		return nil, err
	}

	var active, terminating int
	stuckCounts := make(map[string]int, len(trackedDependencies))
	for _, dep := range trackedDependencies {
		stuckCounts[dep] = 0
	}

	for i := range kennels {
		k := &kennels[i]
		if !k.DeletionTimestamp.IsZero() || k.Status.Phase == agentfarmv1alpha1.KennelPhaseDeleting {
			terminating++
		} else {
			active++
		}
		for _, cond := range k.Status.Conditions {
			if _, tracked := stuckCounts[cond.Type]; tracked && (cond.Status == "False" || cond.Status == "Unknown") {
				stuckCounts[cond.Type]++
			}
		}
	}

	stuckList := make([]StuckDependencySummary, 0, len(trackedDependencies))
	for _, dep := range trackedDependencies {
		stuckList = append(stuckList, StuckDependencySummary{
			Dependency: dep,
			Count:      stuckCounts[dep],
		})
	}

	events := collectReconcileEvents(kennels, k8sEvents)
	if len(events) > maxReconcileEventsLimit {
		events = events[:maxReconcileEventsLimit]
	}

	return &ActivitySummaryResponse{
		Scope: scope,
		Quota: QuotaSummary{
			Used:        active + terminating,
			Active:      active,
			Terminating: terminating,
			Limit:       quotaLimit,
		},
		StuckDependencies: stuckList,
		Events:            events,
		GeneratedAt:       time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// LookupRequestID validates requestID and returns correlated redacted events plus an optional OTel trace URL.
func (s *Service) LookupRequestID(ctx context.Context, caller Caller, requestID string) (*RequestLookupResponse, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	validID, err := validateRequestID(requestID)
	if err != nil {
		return nil, err
	}

	_, kennels, k8sEvents, _, err := s.listVisibleKennelsAndEvents(ctx, caller)
	if err != nil {
		return nil, err
	}

	allEvents := collectReconcileEvents(kennels, k8sEvents)
	matched := make([]ReconcileEvent, 0)
	for _, ev := range allEvents {
		if ev.RequestID == validID {
			matched = append(matched, ev)
		}
	}

	return &RequestLookupResponse{
		RequestID:    validID,
		OTelTraceURL: buildOTelTraceURL(s.OTelTraceURLTemplate, validID),
		Events:       matched,
	}, nil
}
