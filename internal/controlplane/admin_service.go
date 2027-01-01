package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	// AdminSystemNamespace holds Team ConfigMaps and force-delete audit Events.
	AdminSystemNamespace = "agent-sandbox-system"

	// TeamResourceLabelKey marks Team ConfigMaps in agent-sandbox-system.
	TeamResourceLabelKey = "agentfarm.dev/resource"
	// TeamResourceLabelValue is the label value identifying Team ConfigMaps.
	TeamResourceLabelValue = "team"

	// ForceAnnotation matches internal/controller/gatewaykey.go:44 and user_rbac.go:62.
	ForceAnnotation = "agentfarm.dev/force"

	teamUpdatedAtAnnotation = "agentfarm.dev/updated-at"
	maxBudgetNotesLength    = 1024
)

// TeamSummary describes a Team ConfigMap in agent-sandbox-system.
type TeamSummary struct {
	Name        string   `json:"name"`
	Members     []string `json:"members"`
	LeadGroups  []string `json:"leadGroups"`
	BudgetNotes string   `json:"budgetNotes,omitempty"`
	UpdatedAt   string   `json:"updatedAt,omitempty"`
}

// UpdateTeamRequest patches membership, lead groups, and budget notes on a Team ConfigMap.
type UpdateTeamRequest struct {
	Members     []string `json:"members"`
	LeadGroups  []string `json:"leadGroups"`
	BudgetNotes string   `json:"budgetNotes,omitempty"`
}

// AdminUserSummary exposes cluster-scoped User CR state, sandbox counts, and termination blockers.
type AdminUserSummary struct {
	Name                 string             `json:"name"`
	Email                string             `json:"email"`
	DisplayName          string             `json:"displayName,omitempty"`
	Team                 string             `json:"team,omitempty"`
	Namespace            string             `json:"namespace"`
	Conditions           []ConditionSummary `json:"conditions,omitempty"`
	ActiveSandboxes      int                `json:"activeSandboxes"`
	TerminatingSandboxes int                `json:"terminatingSandboxes"`
	TerminatingSeconds   int64              `json:"terminatingSeconds"`
	BlockingKennels      []string           `json:"blockingKennels,omitempty"`
	BlockingFinalizers   []string           `json:"blockingFinalizers,omitempty"`
}

// DeleteUserResponse reports dry-run impact or initiated User deletion.
type DeleteUserResponse struct {
	Status            string   `json:"status"`
	Namespace         string   `json:"namespace"`
	ImpactedResources []string `json:"impactedResources"`
}

// ForceDeleteUserRequest requires explicit acknowledgment of potential orphaned resources.
type ForceDeleteUserRequest struct {
	AcknowledgeOrphans bool `json:"acknowledgeOrphans"`
}

// ForceDeleteUserResponse reports force-delete execution, orphaned resources, and the audit event ref.
type ForceDeleteUserResponse struct {
	Status            string   `json:"status"`
	Namespace         string   `json:"namespace"`
	OrphanedResources []string `json:"orphanedResources"`
	AuditEventRef     string   `json:"auditEventRef"`
}

// IsAdmin returns true iff Service.AdminGroups is non-empty and caller belongs to at least one
// configured admin group. Empty AdminGroups always fails closed (returns false).
func (s *Service) IsAdmin(caller Caller) bool {
	if s == nil || len(s.AdminGroups) == 0 || len(caller.Groups) == 0 {
		return false
	}
	allowed := make(map[string]struct{}, len(s.AdminGroups))
	for _, g := range s.AdminGroups {
		if trimmed := strings.TrimSpace(g); trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return false
	}
	for _, cg := range caller.Groups {
		if _, ok := allowed[strings.TrimSpace(cg)]; ok {
			return true
		}
	}
	return false
}

func (s *Service) requireAdmin(caller Caller) error {
	if s == nil || s.Client == nil {
		return errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if !s.IsAdmin(caller) {
		return fmt.Errorf("%w: platform admin group membership required", ErrPermissionDenied)
	}
	return nil
}

func parseStringListData(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []string
		if err := json.Unmarshal([]byte(trimmed), &list); err == nil {
			return normalizeStringList(list)
		}
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	return normalizeStringList(parts)
}

func normalizeStringList(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		t := strings.TrimSpace(item)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func configMapToTeamSummary(cm *corev1.ConfigMap) TeamSummary {
	name := strings.TrimSpace(cm.Data["name"])
	if name == "" {
		name = strings.TrimPrefix(cm.Name, "team-")
	}
	updatedAt := strings.TrimSpace(cm.Annotations[teamUpdatedAtAnnotation])
	if updatedAt == "" && !cm.CreationTimestamp.IsZero() {
		updatedAt = cm.CreationTimestamp.UTC().Format(time.RFC3339)
	}
	return TeamSummary{
		Name:        name,
		Members:     parseStringListData(cm.Data["members"]),
		LeadGroups:  parseStringListData(cm.Data["leadGroups"]),
		BudgetNotes: strings.TrimSpace(cm.Data["budgetNotes"]),
		UpdatedAt:   updatedAt,
	}
}

// ListTeams returns all Team ConfigMaps in agent-sandbox-system labeled agentfarm.dev/resource=team.
func (s *Service) ListTeams(ctx context.Context, caller Caller) ([]TeamSummary, error) {
	if err := s.requireAdmin(caller); err != nil {
		return nil, err
	}

	var list corev1.ConfigMapList
	if err := s.Client.List(ctx, &list,
		client.InNamespace(AdminSystemNamespace),
		client.MatchingLabels{TeamResourceLabelKey: TeamResourceLabelValue},
	); err != nil {
		return nil, fmt.Errorf("controlplane: list team configmaps: %w", err)
	}

	out := make([]TeamSummary, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, configMapToTeamSummary(&list.Items[i]))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// UpdateTeam patches members, leadGroups, and budgetNotes on an existing Team ConfigMap.
func (s *Service) UpdateTeam(ctx context.Context, caller Caller, name string, req UpdateTeamRequest) (*TeamSummary, error) {
	if err := s.requireAdmin(caller); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(validation.IsDNS1123Label(name)) != 0 {
		return nil, fmt.Errorf("%w: team name must be a valid DNS-1123 label", ErrInvalidArgument)
	}
	budgetNotes := strings.TrimSpace(req.BudgetNotes)
	if len(budgetNotes) > maxBudgetNotesLength {
		return nil, fmt.Errorf("%w: budgetNotes must be at most %d characters", ErrInvalidArgument, maxBudgetNotesLength)
	}

	var list corev1.ConfigMapList
	if err := s.Client.List(ctx, &list,
		client.InNamespace(AdminSystemNamespace),
		client.MatchingLabels{TeamResourceLabelKey: TeamResourceLabelValue},
	); err != nil {
		return nil, fmt.Errorf("controlplane: list team configmaps: %w", err)
	}

	var target *corev1.ConfigMap
	for i := range list.Items {
		cm := &list.Items[i]
		if configMapToTeamSummary(cm).Name == name {
			target = cm
			break
		}
	}
	if target == nil {
		for i := range list.Items {
			cm := &list.Items[i]
			if cm.Name == name {
				target = cm
				break
			}
		}
	}
	if target == nil {
		return nil, fmt.Errorf("%w: team %q not found", ErrNotFound, name)
	}

	members := normalizeStringList(req.Members)
	leadGroups := normalizeStringList(req.LeadGroups)
	membersJSON, err := json.Marshal(members)
	if err != nil {
		return nil, fmt.Errorf("controlplane: encode team members: %w", err)
	}
	leadGroupsJSON, err := json.Marshal(leadGroups)
	if err != nil {
		return nil, fmt.Errorf("controlplane: encode team lead groups: %w", err)
	}

	canonicalName := configMapToTeamSummary(target).Name
	if canonicalName == "" {
		canonicalName = name
	}

	patch := client.MergeFrom(target.DeepCopy())
	if target.Data == nil {
		target.Data = make(map[string]string)
	}
	if target.Annotations == nil {
		target.Annotations = make(map[string]string)
	}
	target.Data["name"] = canonicalName
	target.Data["members"] = string(membersJSON)
	target.Data["leadGroups"] = string(leadGroupsJSON)
	target.Data["budgetNotes"] = budgetNotes
	target.Annotations[teamUpdatedAtAnnotation] = time.Now().UTC().Format(time.RFC3339)

	if err := s.Client.Patch(ctx, target, patch); err != nil {
		return nil, fmt.Errorf("controlplane: patch team configmap: %w", err)
	}
	summary := configMapToTeamSummary(target)
	return &summary, nil
}

// ListUsers returns all cluster-scoped User CRs with live sandbox counts and termination blockers.
func (s *Service) ListUsers(ctx context.Context, caller Caller) ([]AdminUserSummary, error) {
	if err := s.requireAdmin(caller); err != nil {
		return nil, err
	}

	var userList agentfarmv1alpha1.UserList
	if err := s.Client.List(ctx, &userList); err != nil {
		return nil, fmt.Errorf("controlplane: list users: %w", err)
	}

	now := time.Now().UTC()
	out := make([]AdminUserSummary, 0, len(userList.Items))
	for i := range userList.Items {
		u := &userList.Items[i]
		nsName := u.Status.Namespace
		if nsName == "" {
			nsName = u.Name
		}

		var kennels agentfarmv1alpha1.KennelList
		if err := s.Client.List(ctx, &kennels, client.InNamespace(nsName)); err != nil {
			return nil, fmt.Errorf("controlplane: list kennels for user %q: %w", u.Name, err)
		}

		var ns corev1.Namespace
		nsErr := s.Client.Get(ctx, types.NamespacedName{Name: nsName}, &ns)
		hasNS := nsErr == nil

		var terminatingSince time.Time
		if !u.DeletionTimestamp.IsZero() {
			terminatingSince = u.DeletionTimestamp.UTC()
		} else if hasNS && !ns.DeletionTimestamp.IsZero() {
			terminatingSince = ns.DeletionTimestamp.UTC()
		}
		isTerminating := !terminatingSince.IsZero()
		for _, c := range u.Status.Conditions {
			if c.Type == "NamespaceTerminating" && c.Status == "True" {
				isTerminating = true
				if terminatingSince.IsZero() && !c.LastTransitionTime.IsZero() {
					terminatingSince = c.LastTransitionTime.UTC()
				}
			}
		}

		var terminatingSec int64
		if !terminatingSince.IsZero() {
			if diff := int64(now.Sub(terminatingSince).Seconds()); diff > 0 {
				terminatingSec = diff
			}
		}

		var activeCount, terminatingCount int
		blockingKennels := make([]string, 0)
		finalizerSet := make(map[string]struct{})
		blockingFinalizers := make([]string, 0)
		addFinalizer := func(f string) {
			if f == "" {
				return
			}
			if _, ok := finalizerSet[f]; !ok {
				finalizerSet[f] = struct{}{}
				blockingFinalizers = append(blockingFinalizers, f)
			}
		}

		if isTerminating {
			for _, f := range u.Finalizers {
				addFinalizer(f)
			}
			if hasNS {
				for _, f := range ns.Finalizers {
					addFinalizer(f)
				}
				for _, f := range ns.Spec.Finalizers {
					addFinalizer(string(f))
				}
			}
		}

		for j := range kennels.Items {
			k := &kennels.Items[j]
			kTerminating := !k.DeletionTimestamp.IsZero() || k.Status.Phase == agentfarmv1alpha1.KennelPhaseDeleting
			if kTerminating {
				terminatingCount++
			} else {
				activeCount++
			}
			if isTerminating || kTerminating {
				blockingKennels = append(blockingKennels, k.Name)
				for _, f := range k.Finalizers {
					addFinalizer(f)
				}
			}
		}

		sort.Strings(blockingKennels)
		sort.Strings(blockingFinalizers)

		out = append(out, AdminUserSummary{
			Name:                 u.Name,
			Email:                u.Spec.Email,
			DisplayName:          u.Spec.DisplayName,
			Team:                 u.Spec.Team,
			Namespace:            nsName,
			Conditions:           conditionsToSummary(u.Status.Conditions),
			ActiveSandboxes:      activeCount,
			TerminatingSandboxes: terminatingCount,
			TerminatingSeconds:   terminatingSec,
			BlockingKennels:      blockingKennels,
			BlockingFinalizers:   blockingFinalizers,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Email != out[j].Email {
			return out[i].Email < out[j].Email
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func impactedResourcesForUser(u *agentfarmv1alpha1.User, ns string, kennels []agentfarmv1alpha1.Kennel) []string {
	resources := []string{
		fmt.Sprintf("User %s", u.Name),
		fmt.Sprintf("Namespace %s", ns),
	}
	for i := range kennels {
		resources = append(resources, impactedResourcesForKennel(&kennels[i])...)
	}
	return resources
}

// DeleteUser previews impacted resources (dryRun=true) or initiates graceful deletion of a User CR.
func (s *Service) DeleteUser(ctx context.Context, caller Caller, namespace string, dryRun bool) (*DeleteUserResponse, error) {
	if err := s.requireAdmin(caller); err != nil {
		return nil, err
	}
	namespace = strings.TrimSpace(namespace)
	if namespace == "" || len(validation.IsDNS1123Label(namespace)) != 0 {
		return nil, fmt.Errorf("%w: namespace must be a valid DNS-1123 label", ErrInvalidArgument)
	}

	var user agentfarmv1alpha1.User
	if err := s.Client.Get(ctx, types.NamespacedName{Name: namespace}, &user); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: user %q not found", ErrNotFound, namespace)
		}
		return nil, fmt.Errorf("controlplane: get user %q: %w", namespace, err)
	}

	nsName := user.Status.Namespace
	if nsName == "" {
		nsName = user.Name
	}

	var kennels agentfarmv1alpha1.KennelList
	if err := s.Client.List(ctx, &kennels, client.InNamespace(nsName)); err != nil {
		return nil, fmt.Errorf("controlplane: list kennels for user %q: %w", namespace, err)
	}

	impacted := impactedResourcesForUser(&user, nsName, kennels.Items)
	if dryRun {
		return &DeleteUserResponse{
			Status:            "dry-run",
			Namespace:         nsName,
			ImpactedResources: impacted,
		}, nil
	}

	if err := s.Client.Delete(ctx, &user); err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("controlplane: delete user %q: %w", namespace, err)
	}

	return &DeleteUserResponse{
		Status:            "deleting",
		Namespace:         nsName,
		ImpactedResources: impacted,
	}, nil
}

// ForceDeleteUser annotates blocking Kennels and the User CR with agentfarm.dev/force="true",
// initiates deletion, records an audit Event, and returns potentially orphaned resources.
func (s *Service) ForceDeleteUser(ctx context.Context, caller Caller, namespace string, acknowledgeOrphans bool) (*ForceDeleteUserResponse, error) {
	if err := s.requireAdmin(caller); err != nil {
		return nil, err
	}
	if !acknowledgeOrphans {
		return nil, fmt.Errorf("%w: acknowledgeOrphans must be true to force-delete a user", ErrInvalidArgument)
	}
	namespace = strings.TrimSpace(namespace)
	if namespace == "" || len(validation.IsDNS1123Label(namespace)) != 0 {
		return nil, fmt.Errorf("%w: namespace must be a valid DNS-1123 label", ErrInvalidArgument)
	}

	var user agentfarmv1alpha1.User
	if err := s.Client.Get(ctx, types.NamespacedName{Name: namespace}, &user); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: user %q not found", ErrNotFound, namespace)
		}
		return nil, fmt.Errorf("controlplane: get user %q: %w", namespace, err)
	}

	nsName := user.Status.Namespace
	if nsName == "" {
		nsName = user.Name
	}

	var kennels agentfarmv1alpha1.KennelList
	if err := s.Client.List(ctx, &kennels, client.InNamespace(nsName)); err != nil {
		return nil, fmt.Errorf("controlplane: list kennels for force-delete %q: %w", namespace, err)
	}

	orphaned := []string{
		fmt.Sprintf("Namespace %s (verify orphan sweeper cleanup)", nsName),
	}

	for i := range kennels.Items {
		k := &kennels.Items[i]
		hash := strings.TrimPrefix(k.Namespace, "u-")
		orphaned = append(orphaned,
			fmt.Sprintf("Kennel %s/%s", k.Namespace, k.Name),
			fmt.Sprintf("ConfigMap llm/%s-%s-gateway-key", hash, k.Name),
		)

		kPatch := client.MergeFrom(k.DeepCopy())
		if k.Annotations == nil {
			k.Annotations = make(map[string]string)
		}
		k.Annotations[ForceAnnotation] = "true"
		if err := s.Client.Patch(ctx, k, kPatch); err != nil && !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("controlplane: annotate kennel %s/%s for force-delete: %w", k.Namespace, k.Name, err)
		}
		if k.DeletionTimestamp.IsZero() {
			if err := s.Client.Delete(ctx, k); err != nil && !apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("controlplane: delete kennel %s/%s during force-delete: %w", k.Namespace, k.Name, err)
			}
		}
	}

	userPatch := client.MergeFrom(user.DeepCopy())
	if user.Annotations == nil {
		user.Annotations = make(map[string]string)
	}
	user.Annotations[ForceAnnotation] = "true"
	if err := s.Client.Patch(ctx, &user, userPatch); err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("controlplane: annotate user %q for force-delete: %w", namespace, err)
	}
	if user.DeletionTimestamp.IsZero() {
		if err := s.Client.Delete(ctx, &user); err != nil && !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("controlplane: delete user %q during force-delete: %w", namespace, err)
		}
	}

	now := time.Now().UTC()
	eventName := fmt.Sprintf("force-delete-%s-%d", nsName, now.UnixNano())
	if len(eventName) > 63 {
		eventName = fmt.Sprintf("force-delete-%d", now.UnixNano())
	}
	auditEvent := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      eventName,
			Namespace: AdminSystemNamespace,
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:       "User",
			APIVersion: agentfarmv1alpha1.GroupVersion.String(),
			Name:       user.Name,
			UID:        user.UID,
		},
		Reason:  "ForceDeleteUser",
		Message: fmt.Sprintf("Admin %s force-deleted User %s (%s) with %s=true; %d potentially orphaned resource(s) recorded", caller.Subject, user.Name, user.Spec.Email, ForceAnnotation, len(orphaned)),
		Type:    corev1.EventTypeWarning,
		Source: corev1.EventSource{
			Component: "sandbox-controlplane",
		},
		FirstTimestamp: metav1.NewTime(now),
		LastTimestamp:  metav1.NewTime(now),
		Count:          1,
	}
	var auditEventRef string
	if err := s.Client.Create(ctx, auditEvent); err != nil {
		if apierrors.IsAlreadyExists(err) {
			auditEventRef = fmt.Sprintf("%s/%s", AdminSystemNamespace, eventName)
		} else if apierrors.IsNotFound(err) {
			ctrllog.FromContext(ctx).Error(err, "failed to record force-delete audit event; system namespace not found",
				"namespace", AdminSystemNamespace,
				"targetUser", user.Name,
			)
		} else {
			ctrllog.FromContext(ctx).Error(err, "failed to record force-delete audit event",
				"namespace", AdminSystemNamespace,
				"targetUser", user.Name,
			)
			return nil, fmt.Errorf("controlplane: record force-delete audit event: %w", err)
		}
	} else {
		auditEventRef = fmt.Sprintf("%s/%s", AdminSystemNamespace, eventName)
	}

	return &ForceDeleteUserResponse{
		Status:            "force-deleting",
		Namespace:         nsName,
		OrphanedResources: orphaned,
		AuditEventRef:     auditEventRef,
	}, nil
}
