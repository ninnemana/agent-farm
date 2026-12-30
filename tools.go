//go:build tools

// Package tools pins build-time dependencies that are imported in later phases.
package tools

import (
	_ "sigs.k8s.io/agent-sandbox/api/v1beta1"
	_ "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
)
