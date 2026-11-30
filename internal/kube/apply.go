// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/client-go/discovery"
)

// Applied describes one object applied by ApplyYAML.
type Applied struct {
	GVK       schema.GroupVersionKind
	Namespace string
	Name      string
}

func (a Applied) String() string {
	if a.Namespace == "" {
		return a.GVK.Kind + "/" + a.Name
	}
	return a.GVK.Kind + "/" + a.Namespace + "/" + a.Name
}

// ApplyYAML applies a multi-document manifest with server-side apply. CRDs are
// applied first and awaited until Established, then the other objects follow
// in document order.
func (c *Client) ApplyYAML(ctx context.Context, manifests []byte) ([]Applied, error) {
	objs, err := decodeDocuments(manifests)
	if err != nil {
		return nil, err
	}

	var crds, others []*unstructured.Unstructured
	for _, o := range objs {
		if o.GroupVersionKind().GroupKind() == crdGroupKind {
			crds = append(crds, o)
		} else {
			others = append(others, o)
		}
	}

	applied := make([]Applied, 0, len(objs))
	for _, o := range crds {
		a, err := c.applyObject(ctx, o)
		if err != nil {
			return applied, err
		}
		applied = append(applied, a)
	}
	if len(crds) > 0 {
		c.resetDiscovery()
		for _, o := range crds {
			if err := c.waitCRDEstablished(ctx, o.GetName()); err != nil {
				return applied, err
			}
		}
	}
	for _, o := range others {
		a, err := c.applyObject(ctx, o)
		if err != nil {
			return applied, err
		}
		applied = append(applied, a)
	}
	return applied, nil
}

func decodeDocuments(manifests []byte) ([]*unstructured.Unstructured, error) {
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifests), 4096)
	var objs []*unstructured.Unstructured
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(&obj.Object); err != nil {
			if errors.Is(err, io.EOF) {
				return objs, nil
			}
			return nil, fmt.Errorf("decode manifest document %d: %w", len(objs)+1, err)
		}
		if len(obj.Object) == 0 {
			continue
		}
		if obj.GetKind() == "" || obj.GetName() == "" {
			return nil, fmt.Errorf("manifest document %d: kind and metadata.name are required", len(objs)+1)
		}
		objs = append(objs, obj)
	}
}

func (c *Client) applyObject(ctx context.Context, obj *unstructured.Unstructured) (Applied, error) {
	gvk := obj.GroupVersionKind()
	name := obj.GetName()
	mapping, err := c.restMapping(gvk)
	if err != nil {
		return Applied{}, fmt.Errorf("apply %s/%s: resolve resource: %w", gvk.Kind, name, err)
	}

	ns := ""
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		ns = obj.GetNamespace()
		if ns == "" {
			ns = metav1.NamespaceDefault
			obj.SetNamespace(ns)
		}
	}
	a := Applied{GVK: gvk, Namespace: ns, Name: name}

	_, err = c.Dynamic.Resource(mapping.Resource).Namespace(ns).Apply(ctx, name, obj,
		metav1.ApplyOptions{FieldManager: fieldManager, Force: true})
	if err != nil {
		return Applied{}, fmt.Errorf("apply %s: %w", a, err)
	}
	return a, nil
}

// restMapping resolves gvk. A kind unknown to the cached discovery data
// (a CRD installed by Flux after the cache was filled) triggers one refresh.
func (c *Client) restMapping(gvk schema.GroupVersionKind) (*meta.RESTMapping, error) {
	mapping, err := c.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil && meta.IsNoMatchError(err) {
		c.resetDiscovery()
		mapping, err = c.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	}
	return mapping, err
}

// resetDiscovery drops cached discovery data so newly installed CRDs resolve.
func (c *Client) resetDiscovery() {
	if cached, ok := c.Discovery.(discovery.CachedDiscoveryInterface); ok {
		cached.Invalidate()
	}
	if m, ok := c.Mapper.(meta.ResettableRESTMapper); ok {
		m.Reset()
	}
}

// EnsureNamespace creates the namespace if it does not exist.
func (c *Client) EnsureNamespace(ctx context.Context, name string) error {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	_, err := c.Typed.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create namespace %s: %w", name, err)
	}
	return nil
}

// EnsureSecret creates the Secret when absent. An existing Secret is never
// modified; its data is returned with created=false.
func (c *Client) EnsureSecret(ctx context.Context, ns, name string, data map[string][]byte) (map[string][]byte, bool, error) {
	secrets := c.Typed.CoreV1().Secrets(ns)
	existing, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		return existing.Data, false, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, false, fmt.Errorf("get secret %s/%s: %w", ns, name, err)
	}
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Type:       corev1.SecretTypeOpaque,
		Data:       data,
	}
	if _, err := secrets.Create(ctx, s, metav1.CreateOptions{}); err != nil {
		return nil, false, fmt.Errorf("create secret %s/%s: %w", ns, name, err)
	}
	return data, true, nil
}

// EnsureConfigMap server-side applies the ConfigMap, overwriting its data.
func (c *Client) EnsureConfigMap(ctx context.Context, ns, name string, data map[string]string) error {
	cm := corev1ac.ConfigMap(name, ns).WithData(data)
	_, err := c.Typed.CoreV1().ConfigMaps(ns).Apply(ctx, cm, metav1.ApplyOptions{FieldManager: fieldManager, Force: true})
	if err != nil {
		return fmt.Errorf("apply configmap %s/%s: %w", ns, name, err)
	}
	return nil
}

// ReadConfigMap returns the data of a ConfigMap.
func (c *Client) ReadConfigMap(ctx context.Context, ns, name string) (map[string]string, error) {
	cm, err := c.Typed.CoreV1().ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get configmap %s/%s: %w", ns, name, err)
	}
	return cm.Data, nil
}

// ReadSecretKey returns the value of one key of a Secret.
func (c *Client) ReadSecretKey(ctx context.Context, ns, name, key string) ([]byte, error) {
	s, err := c.Typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get secret %s/%s: %w", ns, name, err)
	}
	v, ok := s.Data[key]
	if !ok {
		return nil, fmt.Errorf("secret %s/%s has no key %q", ns, name, key)
	}
	return v, nil
}
