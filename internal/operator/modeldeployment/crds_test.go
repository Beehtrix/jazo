// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
)

func TestRequiredCRDsReportsTheMissingKind(t *testing.T) {
	mapper := meta.NewDefaultRESTMapper(nil)
	err := requiredCRDs(mapper)
	if err == nil || !strings.Contains(err.Error(), "scaledobjects.keda.sh") || !strings.Contains(err.Error(), "install KEDA") {
		t.Fatalf("err = %v, want the missing ScaledObject CRD and the KEDA hint", err)
	}
	mapper.Add(ScaledObjectGVK, meta.RESTScopeNamespace)
	err = requiredCRDs(mapper)
	if err == nil || !strings.Contains(err.Error(), "servicemonitors.monitoring.coreos.com") || !strings.Contains(err.Error(), "kube-prometheus-stack") {
		t.Fatalf("err = %v, want the missing ServiceMonitor CRD and the kube-prometheus-stack hint", err)
	}
	mapper.Add(ServiceMonitorGVK, meta.RESTScopeNamespace)
	if err := requiredCRDs(mapper); err != nil {
		t.Fatalf("err = %v with both kinds known", err)
	}
}
