// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var widgetGVK = schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"}

// staleMapper knows Widget only after Reset, like a discovery cache filled
// before the CRD was installed.
type staleMapper struct {
	meta.RESTMapper
	fresh  meta.RESTMapper
	resets int
}

func (m *staleMapper) Reset() { m.resets++; m.RESTMapper = m.fresh }

func newStaleMapper() *staleMapper {
	fresh := meta.NewDefaultRESTMapper(nil)
	fresh.Add(widgetGVK, meta.RESTScopeNamespace)
	return &staleMapper{RESTMapper: meta.NewDefaultRESTMapper(nil), fresh: fresh}
}

const widgetYAML = `
apiVersion: example.com/v1
kind: Widget
metadata:
  name: w
  namespace: demo
`

func TestApplyYAML_refreshesDiscoveryForUnknownKind(t *testing.T) {
	m := newStaleMapper()
	c := &Client{Dynamic: newApplyFake(), Mapper: m}
	got, err := c.ApplyYAML(context.Background(), []byte(widgetYAML))
	if err != nil {
		t.Fatalf("ApplyYAML: %v", err)
	}
	if len(got) != 1 || got[0].String() != "Widget/demo/w" || m.resets != 1 {
		t.Fatalf("applied %v after %d resets", got, m.resets)
	}
}

func TestDeleteAndExists(t *testing.T) {
	c := &Client{Dynamic: newApplyFake(), Mapper: newStaleMapper()}
	ctx := context.Background()
	if _, err := c.ApplyYAML(ctx, []byte(widgetYAML)); err != nil {
		t.Fatal(err)
	}
	ok, err := c.ObjectExists(ctx, widgetGVK, "demo", "w")
	if err != nil || !ok {
		t.Fatalf("ObjectExists = %v, %v; want true", ok, err)
	}
	if err := c.DeleteObject(ctx, widgetGVK, "demo", "w"); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	ok, err = c.ObjectExists(ctx, widgetGVK, "demo", "w")
	if err != nil || ok {
		t.Fatalf("ObjectExists after delete = %v, %v; want false", ok, err)
	}
	// Deleting an absent object is not an error.
	if err := c.DeleteObject(ctx, widgetGVK, "demo", "w"); err != nil {
		t.Fatalf("DeleteObject (absent): %v", err)
	}
}

func TestGetObject(t *testing.T) {
	c := &Client{Dynamic: newApplyFake(), Mapper: newStaleMapper()}
	ctx := context.Background()
	got, err := c.GetObject(ctx, widgetGVK, "demo", "w")
	if err != nil || got != nil {
		t.Fatalf("GetObject (absent) = %v, %v; want nil, nil", got, err)
	}
	if _, err := c.ApplyYAML(ctx, []byte(widgetYAML)); err != nil {
		t.Fatal(err)
	}
	got, err = c.GetObject(ctx, widgetGVK, "demo", "w")
	if err != nil || got == nil || got.GetName() != "w" || got.GetNamespace() != "demo" {
		t.Fatalf("GetObject = %v, %v", got, err)
	}
}
