package charts_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"text/template"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

type chartMetadata struct {
	APIVersion  string `json:"apiVersion"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Version     string `json:"version"`
	AppVersion  string `json:"appVersion"`
}

type renderedDoc struct {
	File       string
	APIVersion string
	Kind       string
	Name       string
	Namespace  string
	Raw        []byte
	Object     map[string]any
}

func loadChartMetadata(t *testing.T, chartDir string) chartMetadata {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read Chart.yaml in %s: %v", chartDir, err)
	}
	var meta chartMetadata
	if err := yaml.Unmarshal(data, &meta); err != nil {
		t.Fatalf("parse Chart.yaml in %s: %v", chartDir, err)
	}
	return meta
}

func loadValues(t *testing.T, chartDir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(chartDir, "values.yaml"))
	if err != nil {
		t.Fatalf("read values.yaml in %s: %v", chartDir, err)
	}
	var vals map[string]any
	if err := yaml.Unmarshal(data, &vals); err != nil {
		t.Fatalf("parse values.yaml in %s: %v", chartDir, err)
	}
	return vals
}

func deepMerge(base, overlay map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(overlay))
	for k, v := range base {
		out[k] = cloneValue(v)
	}
	for k, v := range overlay {
		if existingMap, ok := out[k].(map[string]any); ok {
			if overlayMap, ok := v.(map[string]any); ok {
				out[k] = deepMerge(existingMap, overlayMap)
				continue
			}
		}
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		cp := make(map[string]any, len(typed))
		for k, val := range typed {
			cp[k] = cloneValue(val)
		}
		return cp
	case []any:
		cp := make([]any, len(typed))
		for i, val := range typed {
			cp[i] = cloneValue(val)
		}
		return cp
	default:
		return typed
	}
}

func isEmpty(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String, reflect.Slice, reflect.Array, reflect.Map:
		return rv.Len() == 0
	case reflect.Bool:
		return !rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() == 0
	default:
		return false
	}
}

func renderChart(t *testing.T, chartDir, releaseName, releaseNamespace string, overrides map[string]any) []renderedDoc {
	t.Helper()
	meta := loadChartMetadata(t, chartDir)
	values := loadValues(t, chartDir)
	if overrides != nil {
		values = deepMerge(values, overrides)
	}

	templatesDir := filepath.Join(chartDir, "templates")
	entries, err := os.ReadDir(templatesDir)
	if err != nil {
		t.Fatalf("read templates directory %s: %v", templatesDir, err)
	}

	var helperFiles []string
	var manifestFiles []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		full := filepath.Join(templatesDir, name)
		switch {
		case strings.HasSuffix(name, ".tpl"):
			helperFiles = append(helperFiles, full)
		case strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml"):
			manifestFiles = append(manifestFiles, full)
		}
	}
	sort.Strings(helperFiles)
	sort.Strings(manifestFiles)

	if len(manifestFiles) == 0 {
		t.Fatalf("no template YAML files found in %s", templatesDir)
	}

	var rootTmpl *template.Template
	funcMap := template.FuncMap{
		"include": func(name string, data any) (string, error) {
			var buf bytes.Buffer
			if err := rootTmpl.ExecuteTemplate(&buf, name, data); err != nil {
				return "", err
			}
			return buf.String(), nil
		},
		"tpl": func(tplStr string, data any) (string, error) {
			sub, err := rootTmpl.Clone()
			if err != nil {
				return "", err
			}
			sub, err = sub.New("inline").Parse(tplStr)
			if err != nil {
				return "", err
			}
			var buf bytes.Buffer
			if err := sub.Execute(&buf, data); err != nil {
				return "", err
			}
			return buf.String(), nil
		},
		"toYaml": func(v any) (string, error) {
			data, err := yaml.Marshal(v)
			if err != nil {
				return "", err
			}
			return strings.TrimSuffix(string(data), "\n"), nil
		},
		"toJson": func(v any) (string, error) {
			data, err := json.Marshal(v)
			if err != nil {
				return "", err
			}
			return string(data), nil
		},
		"indent": func(spaces int, s string) string {
			pad := strings.Repeat(" ", spaces)
			return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
		},
		"nindent": func(spaces int, s string) string {
			pad := strings.Repeat(" ", spaces)
			return "\n" + pad + strings.ReplaceAll(s, "\n", "\n"+pad)
		},
		"quote": func(v any) string {
			return fmt.Sprintf("%q", fmt.Sprint(v))
		},
		"default": func(def, given any) any {
			if isEmpty(given) {
				return def
			}
			return given
		},
		"required": func(msg string, val any) (any, error) {
			if isEmpty(val) {
				return nil, fmt.Errorf("required value missing: %s", msg)
			}
			return val, nil
		},
		"trunc": func(n int, s string) string {
			if n < 0 {
				if -n >= len(s) {
					return s
				}
				return s[len(s)+n:]
			}
			if n >= len(s) {
				return s
			}
			return s[:n]
		},
		"trimSuffix": func(suffix, s string) string {
			return strings.TrimSuffix(s, suffix)
		},
		"trimPrefix": func(prefix, s string) string {
			return strings.TrimPrefix(s, prefix)
		},
		"trim": func(s string) string {
			return strings.TrimSpace(s)
		},
		"replace": func(oldStr, newStr, src string) string {
			return strings.ReplaceAll(src, oldStr, newStr)
		},
		"lower": strings.ToLower,
		"upper": strings.ToUpper,
		"join": func(sep string, v any) string {
			switch items := v.(type) {
			case []string:
				return strings.Join(items, sep)
			case []any:
				parts := make([]string, len(items))
				for i, item := range items {
					parts[i] = fmt.Sprint(item)
				}
				return strings.Join(parts, sep)
			default:
				return fmt.Sprint(v)
			}
		},
		"b64enc": func(s string) string {
			return base64.StdEncoding.EncodeToString([]byte(s))
		},
		"sha256sum": func(s string) string {
			sum := sha256.Sum256([]byte(s))
			return hex.EncodeToString(sum[:])
		},
		"empty": isEmpty,
		"coalesce": func(vals ...any) any {
			for _, v := range vals {
				if !isEmpty(v) {
					return v
				}
			}
			return nil
		},
		"ternary": func(trueVal, falseVal any, cond bool) any {
			if cond {
				return trueVal
			}
			return falseVal
		},
		"hasKey": func(m map[string]any, key string) bool {
			_, ok := m[key]
			return ok
		},
		"list": func(items ...any) []any {
			return items
		},
		"dict": func(kv ...any) (map[string]any, error) {
			if len(kv)%2 != 0 {
				return nil, fmt.Errorf("dict requires even number of arguments")
			}
			m := make(map[string]any, len(kv)/2)
			for i := 0; i < len(kv); i += 2 {
				m[fmt.Sprint(kv[i])] = kv[i+1]
			}
			return m, nil
		},
	}

	rootTmpl = template.New(meta.Name).Funcs(funcMap).Option("missingkey=zero")
	allFiles := append(append([]string(nil), helperFiles...), manifestFiles...)
	for _, f := range allFiles {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read template %s: %v", f, err)
		}
		if _, err := rootTmpl.New(filepath.Base(f)).Parse(string(raw)); err != nil {
			t.Fatalf("parse template %s: %v", f, err)
		}
	}

	ctx := map[string]any{
		"Chart": map[string]any{
			"Name":       meta.Name,
			"Version":    meta.Version,
			"AppVersion": meta.AppVersion,
			"Type":       meta.Type,
		},
		"Release": map[string]any{
			"Name":      releaseName,
			"Namespace": releaseNamespace,
			"Service":   "Helm",
		},
		"Values": values,
	}

	var docs []renderedDoc
	for _, f := range manifestFiles {
		base := filepath.Base(f)
		var buf bytes.Buffer
		if err := rootTmpl.ExecuteTemplate(&buf, base, ctx); err != nil {
			t.Fatalf("render template %s/%s: %v", chartDir, base, err)
		}

		for _, chunk := range splitYAMLDocuments(buf.String()) {
			var obj map[string]any
			if err := yaml.Unmarshal([]byte(chunk), &obj); err != nil {
				t.Fatalf("rendered invalid YAML in %s/%s: %v\n---\n%s", chartDir, base, err, chunk)
			}
			if len(obj) == 0 {
				continue
			}
			apiVersion, _ := obj["apiVersion"].(string)
			kind, _ := obj["kind"].(string)
			if apiVersion == "" || kind == "" {
				t.Fatalf("rendered document in %s/%s missing apiVersion or kind:\n%s", chartDir, base, chunk)
			}
			metaObj, _ := obj["metadata"].(map[string]any)
			name, _ := metaObj["name"].(string)
			ns, _ := metaObj["namespace"].(string)
			if name == "" {
				t.Fatalf("rendered %s in %s/%s missing metadata.name:\n%s", kind, chartDir, base, chunk)
			}
			docs = append(docs, renderedDoc{
				File:       base,
				APIVersion: apiVersion,
				Kind:       kind,
				Name:       name,
				Namespace:  ns,
				Raw:        []byte(chunk),
				Object:     obj,
			})
		}
	}
	return docs
}

func splitYAMLDocuments(rendered string) []string {
	lines := strings.Split(rendered, "\n")
	var chunks []string
	var cur []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "---" {
			if len(cur) > 0 {
				chunks = append(chunks, strings.Join(cur, "\n"))
				cur = nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		chunks = append(chunks, strings.Join(cur, "\n"))
	}

	var nonEmpty []string
	for _, c := range chunks {
		hasContent := false
		for _, line := range strings.Split(c, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				hasContent = true
				break
			}
		}
		if hasContent {
			nonEmpty = append(nonEmpty, c)
		}
	}
	return nonEmpty
}

func findDocsByKind(docs []renderedDoc, kind string) []renderedDoc {
	var matched []renderedDoc
	for _, d := range docs {
		if d.Kind == kind {
			matched = append(matched, d)
		}
	}
	return matched
}

func assertHardenedDeployment(t *testing.T, dep *appsv1.Deployment) {
	t.Helper()
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas < 2 {
		t.Fatalf("deployment %s replicas must be >= 2, got %v", dep.Name, dep.Spec.Replicas)
	}
	podSC := dep.Spec.Template.Spec.SecurityContext
	if podSC == nil || podSC.RunAsNonRoot == nil || !*podSC.RunAsNonRoot {
		t.Fatalf("deployment %s podSecurityContext.runAsNonRoot must be true", dep.Name)
	}
	if podSC.SeccompProfile == nil || podSC.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("deployment %s podSecurityContext.seccompProfile.type must be RuntimeDefault", dep.Name)
	}
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		t.Fatalf("deployment %s has no containers", dep.Name)
	}
	for _, c := range dep.Spec.Template.Spec.Containers {
		sc := c.SecurityContext
		if sc == nil {
			t.Fatalf("deployment %s container %s missing securityContext", dep.Name, c.Name)
		}
		if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
			t.Fatalf("deployment %s container %s securityContext.runAsNonRoot must be true", dep.Name, c.Name)
		}
		if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
			t.Fatalf("deployment %s container %s securityContext.allowPrivilegeEscalation must be false", dep.Name, c.Name)
		}
		if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
			t.Fatalf("deployment %s container %s securityContext.readOnlyRootFilesystem must be true", dep.Name, c.Name)
		}
		if sc.Capabilities == nil || !slices.Contains(sc.Capabilities.Drop, corev1.Capability("ALL")) {
			t.Fatalf("deployment %s container %s securityContext.capabilities.drop must include ALL", dep.Name, c.Name)
		}
	}
}

func assertNoWildcardsOrEscalation(t *testing.T, roleName string, rules []rbacv1.PolicyRule, allowImpersonate bool) {
	t.Helper()
	forbidden := []string{"escalate", "bind"}
	if !allowImpersonate {
		forbidden = append(forbidden, "impersonate")
	}
	for i, r := range rules {
		for _, g := range r.APIGroups {
			if g == "*" {
				t.Fatalf("%s rule[%d] contains wildcard apiGroup", roleName, i)
			}
		}
		for _, res := range r.Resources {
			if res == "*" {
				t.Fatalf("%s rule[%d] contains wildcard resource", roleName, i)
			}
		}
		for _, verb := range r.Verbs {
			if verb == "*" {
				t.Fatalf("%s rule[%d] contains wildcard verb", roleName, i)
			}
			if slices.Contains(forbidden, verb) {
				t.Fatalf("%s rule[%d] contains forbidden verb %q", roleName, i, verb)
			}
		}
	}
}

func normalizePolicyRules(rules []rbacv1.PolicyRule) []string {
	var out []string
	for _, r := range rules {
		groups := append([]string(nil), r.APIGroups...)
		resources := append([]string(nil), r.Resources...)
		verbs := append([]string(nil), r.Verbs...)
		names := append([]string(nil), r.ResourceNames...)
		sort.Strings(groups)
		sort.Strings(resources)
		sort.Strings(verbs)
		sort.Strings(names)
		out = append(out, fmt.Sprintf("g=%v|r=%v|v=%v|n=%v", groups, resources, verbs, names))
	}
	sort.Strings(out)
	return out
}

func hasRule(rules []rbacv1.PolicyRule, apiGroup, resource string, requiredVerbs ...string) bool {
	for _, r := range rules {
		if !slices.Contains(r.APIGroups, apiGroup) || !slices.Contains(r.Resources, resource) {
			continue
		}
		allPresent := true
		for _, v := range requiredVerbs {
			if !slices.Contains(r.Verbs, v) {
				allPresent = false
				break
			}
		}
		if allPresent {
			return true
		}
	}
	return false
}

func assertSelectorConsistency(t *testing.T, docs []renderedDoc) {
	t.Helper()
	deployments := findDocsByKind(docs, "Deployment")
	if len(deployments) != 1 {
		t.Fatalf("expected 1 Deployment for selector check, got %d", len(deployments))
	}
	var dep appsv1.Deployment
	if err := yaml.Unmarshal(deployments[0].Raw, &dep); err != nil {
		t.Fatalf("unmarshal Deployment: %v", err)
	}
	podLabels := dep.Spec.Template.Labels
	if dep.Spec.Selector == nil || len(dep.Spec.Selector.MatchLabels) == 0 {
		t.Fatalf("deployment %s missing selector.matchLabels", dep.Name)
	}
	assertLabelsSubset(t, "Deployment.spec.selector.matchLabels", dep.Spec.Selector.MatchLabels, podLabels)

	for _, svcDoc := range findDocsByKind(docs, "Service") {
		var svc corev1.Service
		if err := yaml.Unmarshal(svcDoc.Raw, &svc); err != nil {
			t.Fatalf("unmarshal Service %s: %v", svcDoc.Name, err)
		}
		assertLabelsSubset(t, "Service "+svc.Name+" selector", svc.Spec.Selector, podLabels)
	}

	for _, pdbDoc := range findDocsByKind(docs, "PodDisruptionBudget") {
		var pdb policyv1.PodDisruptionBudget
		if err := yaml.Unmarshal(pdbDoc.Raw, &pdb); err != nil {
			t.Fatalf("unmarshal PDB %s: %v", pdbDoc.Name, err)
		}
		if pdb.Spec.Selector == nil {
			t.Fatalf("PDB %s missing selector", pdb.Name)
		}
		assertLabelsSubset(t, "PDB "+pdb.Name+" selector", pdb.Spec.Selector.MatchLabels, podLabels)
	}

	for _, npDoc := range findDocsByKind(docs, "NetworkPolicy") {
		var np networkingv1.NetworkPolicy
		if err := yaml.Unmarshal(npDoc.Raw, &np); err != nil {
			t.Fatalf("unmarshal NetworkPolicy %s: %v", npDoc.Name, err)
		}
		assertLabelsSubset(t, "NetworkPolicy "+np.Name+" podSelector", np.Spec.PodSelector.MatchLabels, podLabels)
	}
}

func assertLabelsSubset(t *testing.T, source string, selector, target map[string]string) {
	t.Helper()
	if len(selector) == 0 {
		t.Fatalf("%s has empty selector", source)
	}
	for k, v := range selector {
		if got, ok := target[k]; !ok || got != v {
			t.Errorf("%s label %q=%q not matched by pod labels %v", source, k, v, target)
		}
	}
}

func TestChartMetadataAndSecureDefaults(t *testing.T) {
	charts := []struct {
		dir  string
		name string
	}{
		{dir: "kennel-operator", name: "kennel-operator"},
		{dir: "sandbox-controlplane", name: "sandbox-controlplane"},
	}

	for _, tc := range charts {
		t.Run(tc.name, func(t *testing.T) {
			meta := loadChartMetadata(t, tc.dir)
			if meta.APIVersion != "v2" {
				t.Errorf("Chart.yaml apiVersion = %q, want v2", meta.APIVersion)
			}
			if meta.Name != tc.name {
				t.Errorf("Chart.yaml name = %q, want %q", meta.Name, tc.name)
			}
			if meta.Type != "application" {
				t.Errorf("Chart.yaml type = %q, want application", meta.Type)
			}
			if meta.Version != "0.1.0" || meta.AppVersion != "0.1.0" {
				t.Errorf("Chart.yaml version/appVersion = %q/%q, want 0.1.0/0.1.0", meta.Version, meta.AppVersion)
			}

			vals := loadValues(t, tc.dir)
			replicas, ok := vals["replicaCount"].(float64)
			if !ok || replicas < 2 {
				t.Errorf("values.yaml replicaCount = %v, want >= 2", vals["replicaCount"])
			}
			pdb, _ := vals["pdb"].(map[string]any)
			minAvail, ok := pdb["minAvailable"].(float64)
			if !ok || minAvail < 1 {
				t.Errorf("values.yaml pdb.minAvailable = %v, want >= 1", pdb["minAvailable"])
			}
			podSC, _ := vals["podSecurityContext"].(map[string]any)
			if runAsNonRoot, _ := podSC["runAsNonRoot"].(bool); !runAsNonRoot {
				t.Errorf("values.yaml podSecurityContext.runAsNonRoot must be true")
			}
			sc, _ := vals["securityContext"].(map[string]any)
			if runAsNonRoot, _ := sc["runAsNonRoot"].(bool); !runAsNonRoot {
				t.Errorf("values.yaml securityContext.runAsNonRoot must be true")
			}
			if ro, _ := sc["readOnlyRootFilesystem"].(bool); !ro {
				t.Errorf("values.yaml securityContext.readOnlyRootFilesystem must be true")
			}
			if ape, ok := sc["allowPrivilegeEscalation"].(bool); !ok || ape {
				t.Errorf("values.yaml securityContext.allowPrivilegeEscalation must be explicitly false")
			}
		})
	}
}

func TestKennelOperatorChartDefaultValues(t *testing.T) {
	docs := renderChart(t, "kennel-operator", "kennel-operator", "agent-sandbox-system", nil)

	// Webhook must be disabled by default.
	if webhooks := findDocsByKind(docs, "ValidatingWebhookConfiguration"); len(webhooks) != 0 {
		t.Fatalf("expected no ValidatingWebhookConfiguration by default, got %d", len(webhooks))
	}

	// Verify ClusterRole matches config/rbac/role.yaml 1-to-1 and obeys least privilege.
	clusterRoles := findDocsByKind(docs, "ClusterRole")
	if len(clusterRoles) != 1 {
		t.Fatalf("expected 1 ClusterRole, got %d", len(clusterRoles))
	}
	var cr rbacv1.ClusterRole
	if err := yaml.Unmarshal(clusterRoles[0].Raw, &cr); err != nil {
		t.Fatalf("unmarshal ClusterRole: %v", err)
	}
	assertNoWildcardsOrEscalation(t, cr.Name, cr.Rules, false)

	if !hasRule(cr.Rules, "", "pods", "get", "list", "watch") {
		t.Errorf("ClusterRole missing core pods get/list/watch rule")
	}
	if !hasRule(cr.Rules, "", "pods/log", "get", "list", "watch") {
		t.Errorf("ClusterRole missing core pods/log get/list/watch rule")
	}
	if !hasRule(cr.Rules, "control-plane.agentfarm.dev", "users", "get", "list", "patch", "watch") {
		t.Errorf("ClusterRole missing users patch rule")
	}
	if !hasRule(cr.Rules, "control-plane.agentfarm.dev", "kennels/finalizers", "update") {
		t.Errorf("ClusterRole missing kennels/finalizers update rule")
	}
	if !hasRule(cr.Rules, "", "secrets", "get", "create", "patch", "delete") {
		t.Errorf("ClusterRole missing secrets get/create/patch/delete rule")
	}
	if hasRule(cr.Rules, "", "secrets", "list") || hasRule(cr.Rules, "", "secrets", "watch") {
		t.Errorf("ClusterRole must not grant list/watch on secrets")
	}

	// Compare 1-to-1 against authoritative config/rbac/role.yaml.
	authRaw, err := os.ReadFile(filepath.Join("..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatalf("read config/rbac/role.yaml: %v", err)
	}
	var authCR rbacv1.ClusterRole
	if err := yaml.Unmarshal(authRaw, &authCR); err != nil {
		t.Fatalf("unmarshal config/rbac/role.yaml: %v", err)
	}
	if !slices.Equal(normalizePolicyRules(cr.Rules), normalizePolicyRules(authCR.Rules)) {
		t.Errorf("chart ClusterRole rules drift from config/rbac/role.yaml:\nchart: %v\nconfig: %v",
			normalizePolicyRules(cr.Rules), normalizePolicyRules(authCR.Rules))
	}

	// Leader election Role must exist and contain no wildcards.
	roles := findDocsByKind(docs, "Role")
	if len(roles) != 1 {
		t.Fatalf("expected 1 leader-election Role, got %d", len(roles))
	}
	var leRole rbacv1.Role
	if err := yaml.Unmarshal(roles[0].Raw, &leRole); err != nil {
		t.Fatalf("unmarshal Role: %v", err)
	}
	assertNoWildcardsOrEscalation(t, leRole.Name, leRole.Rules, false)
	if !hasRule(leRole.Rules, "coordination.k8s.io", "leases", "get", "list", "watch", "create", "update", "patch", "delete") {
		t.Errorf("leader-election Role missing leases rule")
	}

	// Deployment hardening and Downward API env vars.
	deployments := findDocsByKind(docs, "Deployment")
	if len(deployments) != 1 {
		t.Fatalf("expected 1 Deployment, got %d", len(deployments))
	}
	var dep appsv1.Deployment
	if err := yaml.Unmarshal(deployments[0].Raw, &dep); err != nil {
		t.Fatalf("unmarshal Deployment: %v", err)
	}
	assertHardenedDeployment(t, &dep)

	container := dep.Spec.Template.Spec.Containers[0]
	envByName := make(map[string]corev1.EnvVar, len(container.Env))
	for _, e := range container.Env {
		envByName[e.Name] = e
	}
	if envByName["POD_NAMESPACE"].ValueFrom == nil || envByName["POD_NAMESPACE"].ValueFrom.FieldRef == nil ||
		envByName["POD_NAMESPACE"].ValueFrom.FieldRef.FieldPath != "metadata.namespace" {
		t.Errorf("Deployment missing Downward API POD_NAMESPACE")
	}
	if envByName["POD_SERVICE_ACCOUNT"].ValueFrom == nil || envByName["POD_SERVICE_ACCOUNT"].ValueFrom.FieldRef == nil ||
		envByName["POD_SERVICE_ACCOUNT"].ValueFrom.FieldRef.FieldPath != "spec.serviceAccountName" {
		t.Errorf("Deployment missing Downward API POD_SERVICE_ACCOUNT")
	}
	if !slices.Contains(container.Args, "--leader-elect") {
		t.Errorf("Deployment missing --leader-elect arg: %v", container.Args)
	}
	if container.LivenessProbe == nil || container.LivenessProbe.HTTPGet == nil || container.LivenessProbe.HTTPGet.Port.IntVal != 8081 {
		t.Errorf("Deployment missing livenessProbe on port 8081")
	}
	if container.ReadinessProbe == nil || container.ReadinessProbe.HTTPGet == nil || container.ReadinessProbe.HTTPGet.Port.IntVal != 8081 {
		t.Errorf("Deployment missing readinessProbe on port 8081")
	}

	// PDB check.
	pdbs := findDocsByKind(docs, "PodDisruptionBudget")
	if len(pdbs) != 1 {
		t.Fatalf("expected 1 PodDisruptionBudget, got %d", len(pdbs))
	}
	var pdb policyv1.PodDisruptionBudget
	if err := yaml.Unmarshal(pdbs[0].Raw, &pdb); err != nil {
		t.Fatalf("unmarshal PodDisruptionBudget: %v", err)
	}
	if pdb.APIVersion != "policy/v1" || pdb.Spec.MinAvailable == nil || pdb.Spec.MinAvailable.IntVal < 1 {
		t.Errorf("PodDisruptionBudget must be policy/v1 with minAvailable >= 1, got %+v", pdb)
	}

	assertSelectorConsistency(t, docs)
}

func TestKennelOperatorChartAllFeaturesEnabled(t *testing.T) {
	overrides := map[string]any{
		"enableESO":                   true,
		"enableProvisioning":          true,
		"enableTenantRBAC":            true,
		"enableInternalNetworkPolicy": true,
		"llmNamespace":                "llm-prod",
		"ciliumEgressHosts":           []any{"github.com", "api.github.com"},
		"presetsDB": map[string]any{
			"existingSecret": "agentfarm-presets",
		},
		"webhook": map[string]any{
			"enabled":              true,
			"certSecretName":       "agentfarm-webhook-cert",
			"operatorUsername":     "system:serviceaccount:agent-sandbox-system:custom-op",
			"allowedImagePrefixes": []any{"ghcr.io/agent-farm/", "gcr.io/distroless/"},
			"gatewayMCPRoles": map[string]any{
				"github": []any{"agentfarm:tenant", "agentfarm:team-lead"},
			},
		},
		"podAnnotations": map[string]any{
			"prometheus.io/scrape": "true",
		},
		"nodeSelector": map[string]any{
			"kubernetes.io/os": "linux",
		},
		"extraArgs": []any{"--zap-log-level=info"},
	}

	docs := renderChart(t, "kennel-operator", "prod", "agent-sandbox-system", overrides)

	// Verify ValidatingWebhookConfiguration.
	webhooks := findDocsByKind(docs, "ValidatingWebhookConfiguration")
	if len(webhooks) != 1 {
		t.Fatalf("expected 1 ValidatingWebhookConfiguration when enabled, got %d", len(webhooks))
	}
	var vwc admissionv1.ValidatingWebhookConfiguration
	if err := yaml.Unmarshal(webhooks[0].Raw, &vwc); err != nil {
		t.Fatalf("unmarshal ValidatingWebhookConfiguration: %v", err)
	}
	if vwc.Annotations["cert-manager.io/inject-ca-from"] == "" {
		t.Errorf("ValidatingWebhookConfiguration missing cert-manager.io/inject-ca-from annotation")
	}
	if len(vwc.Webhooks) != 2 {
		t.Fatalf("expected 2 webhooks, got %d", len(vwc.Webhooks))
	}

	byName := make(map[string]admissionv1.ValidatingWebhook, len(vwc.Webhooks))
	for _, wh := range vwc.Webhooks {
		byName[wh.Name] = wh
		if wh.NamespaceSelector == nil {
			t.Fatalf("webhook %s missing namespaceSelector", wh.Name)
		}
		foundExclusion := false
		for _, expr := range wh.NamespaceSelector.MatchExpressions {
			if expr.Key == "kubernetes.io/metadata.name" && expr.Operator == "NotIn" &&
				slices.Contains(expr.Values, "kube-system") &&
				slices.Contains(expr.Values, "agent-sandbox-system") {
				foundExclusion = true
			}
		}
		if !foundExclusion {
			t.Errorf("webhook %s namespaceSelector must exclude kube-system and agent-sandbox-system", wh.Name)
		}
	}

	secWH, ok := byName["security.kennel.agentfarm.dev"]
	if !ok || secWH.FailurePolicy == nil || *secWH.FailurePolicy != admissionv1.Fail {
		t.Errorf("security.kennel.agentfarm.dev must have failurePolicy: Fail")
	}
	advWH, ok := byName["advisory.kennel.agentfarm.dev"]
	if !ok || advWH.FailurePolicy == nil || *advWH.FailurePolicy != admissionv1.Ignore {
		t.Errorf("advisory.kennel.agentfarm.dev must have failurePolicy: Ignore")
	}

	// Verify Deployment wires all enabled flags and secret mounts.
	deployments := findDocsByKind(docs, "Deployment")
	if len(deployments) != 1 {
		t.Fatalf("expected 1 Deployment, got %d", len(deployments))
	}
	var dep appsv1.Deployment
	if err := yaml.Unmarshal(deployments[0].Raw, &dep); err != nil {
		t.Fatalf("unmarshal Deployment: %v", err)
	}
	assertHardenedDeployment(t, &dep)

	container := dep.Spec.Template.Spec.Containers[0]
	for _, requiredArg := range []string{
		"--enable-eso",
		"--enable-provisioning",
		"--enable-tenant-rbac",
		"--enable-internal-network-policy",
		"--llm-namespace=llm-prod",
		"--cilium-egress-hosts=github.com,api.github.com",
		"--presets-db-url-file=/var/run/secrets/agentfarm/presets-db/url",
		"--webhook-cert-dir=/tmp/k8s-webhook-server/serving-certs",
	} {
		if !slices.Contains(container.Args, requiredArg) {
			t.Errorf("Deployment missing arg %q in %v", requiredArg, container.Args)
		}
	}

	mountPaths := make(map[string]bool)
	for _, vm := range container.VolumeMounts {
		if !vm.ReadOnly {
			t.Errorf("volumeMount %s must be readOnly", vm.Name)
		}
		mountPaths[vm.MountPath] = true
	}
	if !mountPaths["/var/run/secrets/agentfarm/presets-db"] {
		t.Errorf("Deployment missing presets-db Secret volumeMount")
	}
	if !mountPaths["/tmp/k8s-webhook-server/serving-certs"] {
		t.Errorf("Deployment missing webhook cert Secret volumeMount")
	}

	// Verify both metrics and webhook Services exist.
	services := findDocsByKind(docs, "Service")
	if len(services) != 2 {
		t.Fatalf("expected 2 Services (metrics + webhook) when webhook enabled, got %d", len(services))
	}

	// Verify ConfigMap renders valid JSON for gatewayMCPRoles and joined allowedImagePrefixes.
	cms := findDocsByKind(docs, "ConfigMap")
	if len(cms) != 1 {
		t.Fatalf("expected 1 ConfigMap, got %d", len(cms))
	}
	var cm corev1.ConfigMap
	if err := yaml.Unmarshal(cms[0].Raw, &cm); err != nil {
		t.Fatalf("unmarshal ConfigMap: %v", err)
	}
	if cm.Data["allowedImagePrefixes"] != "ghcr.io/agent-farm/,gcr.io/distroless/" {
		t.Errorf("ConfigMap allowedImagePrefixes = %q", cm.Data["allowedImagePrefixes"])
	}
	var parsedRoles map[string][]string
	if err := json.Unmarshal([]byte(cm.Data["gatewayMCPRoles"]), &parsedRoles); err != nil {
		t.Fatalf("ConfigMap gatewayMCPRoles is not valid JSON: %v (raw=%q)", err, cm.Data["gatewayMCPRoles"])
	}
	if !slices.Equal(parsedRoles["github"], []string{"agentfarm:tenant", "agentfarm:team-lead"}) {
		t.Errorf("ConfigMap gatewayMCPRoles[github] = %v", parsedRoles["github"])
	}

	assertSelectorConsistency(t, docs)
}

func TestSandboxControlplaneChartDefaultValues(t *testing.T) {
	docs := renderChart(t, "sandbox-controlplane", "sandbox-controlplane", "agent-sandbox-system", nil)

	// ExternalSecret must not render by default.
	if es := findDocsByKind(docs, "ExternalSecret"); len(es) != 0 {
		t.Fatalf("expected no ExternalSecret by default, got %d", len(es))
	}

	// Verify Deployment hardening, signing key mount, and flags.
	deployments := findDocsByKind(docs, "Deployment")
	if len(deployments) != 1 {
		t.Fatalf("expected 1 Deployment, got %d", len(deployments))
	}
	var dep appsv1.Deployment
	if err := yaml.Unmarshal(deployments[0].Raw, &dep); err != nil {
		t.Fatalf("unmarshal Deployment: %v", err)
	}
	assertHardenedDeployment(t, &dep)

	container := dep.Spec.Template.Spec.Containers[0]
	for _, requiredArg := range []string{
		"--listen-addr=:8080",
		"--metrics-addr=:9090",
		"--token-ttl=1h",
		"--signing-key-file=/var/run/secrets/agentfarm/signing-key/key.json",
		"--enable-sar",
		"--impersonate-caller",
		"--enable-orphan-sweeper",
		"--orphan-sweep-interval=15m",
		"--orphan-grace-period=24h",
	} {
		if !slices.Contains(container.Args, requiredArg) {
			t.Errorf("Deployment missing arg %q in %v", requiredArg, container.Args)
		}
	}
	for _, forbiddenPrefix := range []string{
		"--publish-router-keys",
		"--router-keys-namespace=",
		"--router-keys-prefix=",
		"--router-deployment=",
		"--router-base-url=",
		"--gateway-url=",
		"--openui-prompt-file=",
		"--bff-oidc-client-id=",
		"--bff-oidc-client-secret-file=",
		"--bff-redirect-url=",
		"--bff-session-secret-file=",
		"--allow-insecure-cookies",
	} {
		for _, arg := range container.Args {
			if arg == forbiddenPrefix || strings.HasPrefix(arg, forbiddenPrefix) {
				t.Errorf("Deployment must not pass optional arg %q by default", arg)
			}
		}
	}

	foundSigningMount := false
	for _, vm := range container.VolumeMounts {
		if vm.MountPath == "/var/run/secrets/agentfarm/signing-key" && vm.ReadOnly {
			foundSigningMount = true
		}
		if strings.HasPrefix(vm.MountPath, "/var/run/secrets/agentfarm/bff-") || vm.MountPath == "/var/run/config/agentfarm/openui" {
			t.Errorf("Deployment must not mount optional BFF/OpenUI path %q by default", vm.MountPath)
		}
	}
	if !foundSigningMount {
		t.Errorf("Deployment missing read-only signing-key mount at /var/run/secrets/agentfarm/signing-key")
	}

	// Verify ClusterRole & namespaced Role.
	clusterRoles := findDocsByKind(docs, "ClusterRole")
	if len(clusterRoles) != 1 {
		t.Fatalf("expected 1 ClusterRole, got %d", len(clusterRoles))
	}
	var cr rbacv1.ClusterRole
	if err := yaml.Unmarshal(clusterRoles[0].Raw, &cr); err != nil {
		t.Fatalf("unmarshal ClusterRole: %v", err)
	}
	assertNoWildcardsOrEscalation(t, cr.Name, cr.Rules, true)
	if !hasRule(cr.Rules, "control-plane.agentfarm.dev", "users", "create", "delete", "get", "list", "patch", "update", "watch") {
		t.Errorf("ClusterRole missing users CRUD rule")
	}
	if !hasRule(cr.Rules, "control-plane.agentfarm.dev", "kennels", "create", "delete", "get", "list", "patch", "update", "watch") {
		t.Errorf("ClusterRole missing kennels CRUD rule")
	}
	if !hasRule(cr.Rules, "", "namespaces", "get", "list", "watch", "delete") {
		t.Errorf("ClusterRole missing namespaces get/list/watch/delete rule")
	}
	if !hasRule(cr.Rules, "authorization.k8s.io", "subjectaccessreviews", "create") {
		t.Errorf("ClusterRole missing subjectaccessreviews create rule")
	}
	if !hasRule(cr.Rules, "", "users", "impersonate") || !hasRule(cr.Rules, "", "groups", "impersonate") {
		t.Errorf("ClusterRole missing users/groups impersonate rule when impersonateCaller=true")
	}

	// router-keys Role and RoleBinding must not render when routerKeys.enabled=false (default).
	if roles := findDocsByKind(docs, "Role"); len(roles) != 0 {
		t.Fatalf("expected 0 namespaced Roles when routerKeys.enabled=false, got %d", len(roles))
	}
	if roleBindings := findDocsByKind(docs, "RoleBinding"); len(roleBindings) != 0 {
		t.Fatalf("expected 0 namespaced RoleBindings when routerKeys.enabled=false, got %d", len(roleBindings))
	}

	// Verify NetworkPolicy.
	nps := findDocsByKind(docs, "NetworkPolicy")
	if len(nps) != 1 {
		t.Fatalf("expected 1 NetworkPolicy, got %d", len(nps))
	}
	var np networkingv1.NetworkPolicy
	if err := yaml.Unmarshal(nps[0].Raw, &np); err != nil {
		t.Fatalf("unmarshal NetworkPolicy: %v", err)
	}
	if !slices.Contains(np.Spec.PolicyTypes, networkingv1.PolicyTypeIngress) ||
		!slices.Contains(np.Spec.PolicyTypes, networkingv1.PolicyTypeEgress) {
		t.Errorf("NetworkPolicy must enforce both Ingress and Egress policyTypes")
	}
	var ingressPorts, egressPorts []int32
	for _, ing := range np.Spec.Ingress {
		for _, p := range ing.Ports {
			if p.Port != nil {
				ingressPorts = append(ingressPorts, p.Port.IntVal)
			}
		}
	}
	for _, eg := range np.Spec.Egress {
		for _, p := range eg.Ports {
			if p.Port != nil {
				egressPorts = append(egressPorts, p.Port.IntVal)
			}
		}
	}
	if !slices.Contains(ingressPorts, 8080) || !slices.Contains(ingressPorts, 9090) {
		t.Errorf("NetworkPolicy ingress must allow 8080 and 9090, got %v", ingressPorts)
	}
	if !slices.Contains(egressPorts, 53) || !slices.Contains(egressPorts, 443) || !slices.Contains(egressPorts, 6443) {
		t.Errorf("NetworkPolicy egress must allow 53, 443, and 6443, got %v", egressPorts)
	}

	// Verify PDB.
	pdbs := findDocsByKind(docs, "PodDisruptionBudget")
	if len(pdbs) != 1 {
		t.Fatalf("expected 1 PodDisruptionBudget, got %d", len(pdbs))
	}
	var pdb policyv1.PodDisruptionBudget
	if err := yaml.Unmarshal(pdbs[0].Raw, &pdb); err != nil {
		t.Fatalf("unmarshal PodDisruptionBudget: %v", err)
	}
	if pdb.APIVersion != "policy/v1" || pdb.Spec.MinAvailable == nil || pdb.Spec.MinAvailable.IntVal < 1 {
		t.Errorf("PodDisruptionBudget must be policy/v1 with minAvailable >= 1")
	}

	assertSelectorConsistency(t, docs)
}

func TestSandboxControlplaneChartFeaturesEnabled(t *testing.T) {
	overrides := map[string]any{
		"impersonateCaller": false,
		"okta": map[string]any{
			"issuer":      "https://example.okta.com/oauth2/default",
			"audience":    "api://agentfarm",
			"clientID":    "0oa123456789",
			"groupsClaim": "groups",
		},
		"routerKeys": map[string]any{
			"enabled":           true,
			"rolloutDeployment": "sandbox-router",
		},
		"externalSecrets": map[string]any{
			"enabled": true,
			"signingKeyRemoteRef": map[string]any{
				"key":      "agentfarm/sandbox-controlplane/signing-key",
				"property": "key_json",
			},
		},
		"bearerTokens": map[string]any{
			"existingSecret": "controlplane-bearer-tokens",
		},
		"networkPolicy": map[string]any{
			"ingressFrom": []any{
				map[string]any{
					"namespaceSelector": map[string]any{
						"matchLabels": map[string]any{"kubernetes.io/metadata.name": "ingress-nginx"},
					},
				},
			},
			"metricsFrom": []any{
				map[string]any{
					"namespaceSelector": map[string]any{
						"matchLabels": map[string]any{"kubernetes.io/metadata.name": "monitoring"},
					},
				},
			},
			"kubeAPICIDR":      "10.96.0.1/32",
			"httpsEgressCIDRs": []any{"0.0.0.0/0"},
		},
		"podAnnotations": map[string]any{
			"prometheus.io/scrape": "true",
		},
		"extraArgs": []any{"--zap-log-level=info"},
	}

	docs := renderChart(t, "sandbox-controlplane", "prod", "agent-sandbox-system", overrides)

	// ExternalSecret must render with external-secrets.io/v1 when enabled.
	esDocs := findDocsByKind(docs, "ExternalSecret")
	if len(esDocs) != 1 {
		t.Fatalf("expected 1 ExternalSecret when externalSecrets.enabled=true, got %d", len(esDocs))
	}
	if esDocs[0].APIVersion != "external-secrets.io/v1" {
		t.Errorf("ExternalSecret apiVersion = %q, want external-secrets.io/v1", esDocs[0].APIVersion)
	}
	spec, _ := esDocs[0].Object["spec"].(map[string]any)
	target, _ := spec["target"].(map[string]any)
	if target["name"] != "sandbox-controlplane-signing-key" {
		t.Errorf("ExternalSecret target.name = %v, want sandbox-controlplane-signing-key", target["name"])
	}

	// ClusterRole must NOT grant impersonate when impersonateCaller=false.
	clusterRoles := findDocsByKind(docs, "ClusterRole")
	var cr rbacv1.ClusterRole
	if err := yaml.Unmarshal(clusterRoles[0].Raw, &cr); err != nil {
		t.Fatalf("unmarshal ClusterRole: %v", err)
	}
	assertNoWildcardsOrEscalation(t, cr.Name, cr.Rules, false)

	// Namespaced Role & RoleBinding must render when routerKeys.enabled=true,
	// granting only create/get on configmaps and scoped deployments get/patch.
	roles := findDocsByKind(docs, "Role")
	if len(roles) != 1 {
		t.Fatalf("expected 1 namespaced Role when routerKeys.enabled=true, got %d", len(roles))
	}
	roleBindings := findDocsByKind(docs, "RoleBinding")
	if len(roleBindings) != 1 {
		t.Fatalf("expected 1 namespaced RoleBinding when routerKeys.enabled=true, got %d", len(roleBindings))
	}
	var role rbacv1.Role
	if err := yaml.Unmarshal(roles[0].Raw, &role); err != nil {
		t.Fatalf("unmarshal Role: %v", err)
	}
	assertNoWildcardsOrEscalation(t, role.Name, role.Rules, false)
	if !hasRule(role.Rules, "", "configmaps", "create", "get") {
		t.Errorf("namespaced Role missing configmaps create+get rule for router-keys: %+v", role.Rules)
	}
	for _, forbiddenVerb := range []string{"list", "watch", "update", "patch"} {
		if hasRule(role.Rules, "", "configmaps", forbiddenVerb) {
			t.Errorf("namespaced Role must not grant configmaps verb %q: %+v", forbiddenVerb, role.Rules)
		}
	}
	for _, r := range role.Rules {
		if slices.Contains(r.APIGroups, "") && slices.Contains(r.Resources, "configmaps") {
			gotVerbs := append([]string(nil), r.Verbs...)
			sort.Strings(gotVerbs)
			if !slices.Equal(gotVerbs, []string{"create", "get"}) {
				t.Errorf("namespaced Role configmaps verbs = %v, want [create get]", gotVerbs)
			}
		}
	}
	foundRollout := false
	for _, r := range role.Rules {
		if slices.Contains(r.APIGroups, "apps") && slices.Contains(r.Resources, "deployments") &&
			slices.Contains(r.Verbs, "get") && slices.Contains(r.Verbs, "patch") &&
			slices.Equal(r.ResourceNames, []string{"sandbox-router"}) {
			foundRollout = true
		}
	}
	if !foundRollout {
		t.Errorf("namespaced Role missing scoped apps/deployments get+patch rule for sandbox-router: %+v", role.Rules)
	}

	// Deployment must include Okta flags and omit --impersonate-caller.
	deployments := findDocsByKind(docs, "Deployment")
	var dep appsv1.Deployment
	if err := yaml.Unmarshal(deployments[0].Raw, &dep); err != nil {
		t.Fatalf("unmarshal Deployment: %v", err)
	}
	assertHardenedDeployment(t, &dep)
	args := dep.Spec.Template.Spec.Containers[0].Args
	for _, expected := range []string{
		"--metrics-addr=:9090",
		"--okta-issuer=https://example.okta.com/oauth2/default",
		"--okta-audience=api://agentfarm",
		"--okta-client-id=0oa123456789",
		"--okta-groups-claim=groups",
		"--publish-router-keys",
		"--router-keys-namespace=agent-sandbox-system",
		"--router-keys-prefix=agentfarm-router-keys-",
		"--router-deployment=sandbox-router",
		"--enable-orphan-sweeper",
		"--orphan-sweep-interval=15m",
		"--orphan-grace-period=24h",
	} {
		if !slices.Contains(args, expected) {
			t.Errorf("Deployment missing arg %q in %v", expected, args)
		}
	}
	if slices.Contains(args, "--impersonate-caller") {
		t.Errorf("Deployment must not pass --impersonate-caller when impersonateCaller=false")
	}
	if !slices.Contains(args, "--bearer-tokens-file=/var/run/secrets/agentfarm/bearer-tokens/tokens.json") {
		t.Errorf("Deployment missing --bearer-tokens-file arg in %v", args)
	}

	assertSelectorConsistency(t, docs)

	// Verify disabling orphanSweeper and overriding routerKeys.namespace works cleanly.
	disabledDocs := renderChart(t, "sandbox-controlplane", "prod", "agent-sandbox-system", map[string]any{
		"orphanSweeper": map[string]any{
			"enabled": false,
		},
		"routerKeys": map[string]any{
			"enabled":   true,
			"namespace": "router-ns",
		},
	})
	var disabledDep appsv1.Deployment
	if err := yaml.Unmarshal(findDocsByKind(disabledDocs, "Deployment")[0].Raw, &disabledDep); err != nil {
		t.Fatalf("unmarshal Deployment: %v", err)
	}
	disabledArgs := disabledDep.Spec.Template.Spec.Containers[0].Args
	for _, forbiddenPrefix := range []string{
		"--enable-orphan-sweeper",
		"--orphan-sweep-interval=",
		"--orphan-grace-period=",
		"--router-deployment=",
	} {
		for _, arg := range disabledArgs {
			if arg == forbiddenPrefix || strings.HasPrefix(arg, forbiddenPrefix) {
				t.Errorf("Deployment must not pass %q when disabled/unset", arg)
			}
		}
	}
	if !slices.Contains(disabledArgs, "--router-keys-namespace=router-ns") {
		t.Errorf("Deployment missing custom --router-keys-namespace=router-ns in %v", disabledArgs)
	}
	disabledRoles := findDocsByKind(disabledDocs, "Role")
	if len(disabledRoles) != 1 || disabledRoles[0].Namespace != "router-ns" {
		t.Errorf("expected router-keys Role in custom namespace router-ns, got %+v", disabledRoles)
	} else {
		var disabledRole rbacv1.Role
		if err := yaml.Unmarshal(disabledRoles[0].Raw, &disabledRole); err != nil {
			t.Fatalf("unmarshal disabled Role: %v", err)
		}
		if hasRule(disabledRole.Rules, "apps", "deployments", "patch") {
			t.Errorf("namespaced Role must not grant deployments patch when routerKeys.rolloutDeployment is empty")
		}
	}
	disabledRoleBindings := findDocsByKind(disabledDocs, "RoleBinding")
	if len(disabledRoleBindings) != 1 || disabledRoleBindings[0].Namespace != "router-ns" {
		t.Errorf("expected router-keys RoleBinding in custom namespace router-ns, got %+v", disabledRoleBindings)
	}
}

func TestSandboxControlplaneChartBFFGatewayAndOpenUIPrompt(t *testing.T) {
	overrides := map[string]any{
		"routerBaseURL": "https://router.agentfarm.example.com",
		"gatewayURL":    "https://gateway.agentfarm.example.com/v1/chat/completions",
		"openuiPrompt": map[string]any{
			"existingConfigMap": "agentfarm-openui-prompt",
			"key":               "prompt.txt",
		},
		"bff": map[string]any{
			"enabled":                        true,
			"oidcClientID":                   "agentfarm-web-client",
			"redirectURL":                    "https://app.agentfarm.example.com/auth/callback",
			"oidcClientSecretExistingSecret": "agentfarm-bff-oidc-secret",
			"oidcClientSecretKey":            "oidc-secret",
			"sessionSecretExistingSecret":    "agentfarm-bff-session-secret",
			"sessionSecretKey":               "cookie-key",
			"allowInsecureCookies":           true,
		},
	}

	docs := renderChart(t, "sandbox-controlplane", "prod", "agent-sandbox-system", overrides)
	deployments := findDocsByKind(docs, "Deployment")
	if len(deployments) != 1 {
		t.Fatalf("expected 1 Deployment, got %d", len(deployments))
	}
	var dep appsv1.Deployment
	if err := yaml.Unmarshal(deployments[0].Raw, &dep); err != nil {
		t.Fatalf("unmarshal Deployment: %v", err)
	}
	assertHardenedDeployment(t, &dep)

	container := dep.Spec.Template.Spec.Containers[0]
	for _, wantArg := range []string{
		"--router-base-url=https://router.agentfarm.example.com",
		"--gateway-url=https://gateway.agentfarm.example.com/v1/chat/completions",
		"--openui-prompt-file=/var/run/config/agentfarm/openui/prompt.txt",
		"--bff-oidc-client-id=agentfarm-web-client",
		"--bff-oidc-client-secret-file=/var/run/secrets/agentfarm/bff-oidc-client-secret/oidc-secret",
		"--bff-redirect-url=https://app.agentfarm.example.com/auth/callback",
		"--bff-session-secret-file=/var/run/secrets/agentfarm/bff-session-secret/cookie-key",
		"--allow-insecure-cookies",
	} {
		if !slices.Contains(container.Args, wantArg) {
			t.Errorf("Deployment missing arg %q in %v", wantArg, container.Args)
		}
	}

	wantMounts := map[string]bool{
		"/var/run/config/agentfarm/openui":                  false,
		"/var/run/secrets/agentfarm/bff-oidc-client-secret": false,
		"/var/run/secrets/agentfarm/bff-session-secret":     false,
	}
	for _, vm := range container.VolumeMounts {
		if _, tracked := wantMounts[vm.MountPath]; tracked {
			if !vm.ReadOnly {
				t.Errorf("volumeMount %q must be readOnly", vm.MountPath)
			}
			wantMounts[vm.MountPath] = true
		}
	}
	for path, found := range wantMounts {
		if !found {
			t.Errorf("Deployment missing read-only mount %q", path)
		}
	}

	var foundPromptCM, foundClientSec, foundSessionSec bool
	for _, vol := range dep.Spec.Template.Spec.Volumes {
		switch vol.Name {
		case "openui-prompt":
			if vol.ConfigMap != nil && vol.ConfigMap.Name == "agentfarm-openui-prompt" {
				foundPromptCM = true
			}
		case "bff-oidc-client-secret":
			if vol.Secret != nil && vol.Secret.SecretName == "agentfarm-bff-oidc-secret" {
				foundClientSec = true
			}
		case "bff-session-secret":
			if vol.Secret != nil && vol.Secret.SecretName == "agentfarm-bff-session-secret" {
				foundSessionSec = true
			}
		}
	}
	if !foundPromptCM || !foundClientSec || !foundSessionSec {
		t.Errorf("missing expected volumes: prompt=%v clientSecret=%v sessionSecret=%v", foundPromptCM, foundClientSec, foundSessionSec)
	}

	// Verify bff.enabled=false suppresses BFF flags/mounts even if secret names are populated.
	disabledBFFDocs := renderChart(t, "sandbox-controlplane", "prod", "agent-sandbox-system", map[string]any{
		"bff": map[string]any{
			"enabled":                        false,
			"oidcClientID":                   "should-not-appear",
			"redirectURL":                    "https://should-not-appear/auth/callback",
			"oidcClientSecretExistingSecret": "should-not-mount-1",
			"sessionSecretExistingSecret":    "should-not-mount-2",
			"allowInsecureCookies":           true,
		},
	})
	var disabledBFFDep appsv1.Deployment
	if err := yaml.Unmarshal(findDocsByKind(disabledBFFDocs, "Deployment")[0].Raw, &disabledBFFDep); err != nil {
		t.Fatalf("unmarshal disabled-BFF Deployment: %v", err)
	}
	for _, arg := range disabledBFFDep.Spec.Template.Spec.Containers[0].Args {
		if strings.HasPrefix(arg, "--bff-") || arg == "--allow-insecure-cookies" {
			t.Errorf("Deployment must not pass BFF arg %q when bff.enabled=false", arg)
		}
	}
	for _, vm := range disabledBFFDep.Spec.Template.Spec.Containers[0].VolumeMounts {
		if strings.HasPrefix(vm.MountPath, "/var/run/secrets/agentfarm/bff-") {
			t.Errorf("Deployment must not mount %q when bff.enabled=false", vm.MountPath)
		}
	}
}
