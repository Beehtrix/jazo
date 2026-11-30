// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package tenant

import (
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// QueueGVK is the KAI Scheduler Queue kind, applied per tenant when KAI is installed.
var QueueGVK = schema.GroupVersionKind{Group: "scheduling.run.ai", Version: "v2", Kind: "Queue"}

// KAIDetector returns a HasKAI func that reports, on every call, whether mapper
// knows the KAI Queue kind. A missing kind (meta.IsNoMatchError) means KAI is
// not installed; any other discovery failure is also reported as absent, and
// the next reconcile looks again.
func KAIDetector(mapper meta.RESTMapper) func() bool {
	return func() bool {
		_, err := mapper.RESTMapping(QueueGVK.GroupKind(), QueueGVK.Version)
		return err == nil
	}
}
