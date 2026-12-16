/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	namespaceclassv1 "github.com/aldenjenkins/namespaceclass-operator/api/v1"
)

const clusterScopedNameMax = 253

// clusterScopedObjectName returns a name unique to this namespace. The suffix is
// a hash of the namespace and the template name so two namespaces cannot claim
// the same cluster-scoped object, including when hyphenated names would otherwise
// concatenate to the same string.
func clusterScopedObjectName(namespace, name string) string {
	sum := sha256.Sum256([]byte(namespace + "\x00" + name))
	suffix := hex.EncodeToString(sum[:3])
	full := name + "-" + namespace + "-" + suffix
	if len(full) <= clusterScopedNameMax {
		return full
	}
	budget := clusterScopedNameMax - len(suffix) - 1
	base := name + "-" + namespace
	if budget > len(base) {
		budget = len(base)
	}
	for budget > 0 && base[budget-1] == '-' {
		budget--
	}
	if budget == 0 {
		return suffix
	}
	return base[:budget] + "-" + suffix
}

func (r *NamespaceClassReconciler) renderResources(class *namespaceclassv1.NamespaceClass, namespace string) ([]*unstructured.Unstructured, error) {
	desired := make([]*unstructured.Unstructured, 0, len(class.Spec.Resources))
	seen := make(map[string]struct{}, len(class.Spec.Resources))
	for i, raw := range class.Spec.Resources {
		obj, err := decodeTemplate(raw)
		if err != nil {
			return nil, fmt.Errorf("resource %d: %w", i+1, err)
		}
		if err := r.placeObject(obj, namespace); err != nil {
			return nil, fmt.Errorf("resource %d: %w", i+1, err)
		}
		stampManaged(obj, class.Name)
		entry := entryFromObject(obj)
		if _, exists := seen[entry.id()]; exists {
			return nil, fmt.Errorf("resource %d: duplicate %s %s", i+1, obj.GetKind(), obj.GetName())
		}
		seen[entry.id()] = struct{}{}
		desired = append(desired, obj)
	}
	return desired, nil
}

func decodeTemplate(raw runtime.RawExtension) (*unstructured.Unstructured, error) {
	data := raw.Raw
	if len(data) == 0 && raw.Object != nil {
		var err error
		data, err = json.Marshal(raw.Object)
		if err != nil {
			return nil, fmt.Errorf("could not marshal manifest: %w", err)
		}
	}
	if len(data) == 0 || string(data) == "null" {
		return nil, fmt.Errorf("manifest is empty")
	}
	obj := &unstructured.Unstructured{}
	if err := obj.UnmarshalJSON(data); err != nil {
		return nil, fmt.Errorf("could not parse manifest: %w", err)
	}
	if obj.GetAPIVersion() == "" || obj.GetKind() == "" {
		return nil, fmt.Errorf("apiVersion and kind are required")
	}
	if obj.GetName() == "" {
		return nil, fmt.Errorf("metadata.name is required")
	}
	stripServerFields(obj)
	return obj, nil
}

func stripServerFields(obj *unstructured.Unstructured) {
	obj.SetResourceVersion("")
	obj.SetUID("")
	obj.SetGeneration(0)
	obj.SetManagedFields(nil)
	obj.SetCreationTimestamp(metav1.Time{})
	obj.SetSelfLink("")
	unstructured.RemoveNestedField(obj.Object, "metadata", "resourceVersion")
	unstructured.RemoveNestedField(obj.Object, "metadata", "uid")
	unstructured.RemoveNestedField(obj.Object, "metadata", "generation")
	unstructured.RemoveNestedField(obj.Object, "metadata", "managedFields")
	unstructured.RemoveNestedField(obj.Object, "metadata", "creationTimestamp")
	unstructured.RemoveNestedField(obj.Object, "metadata", "selfLink")
	unstructured.RemoveNestedField(obj.Object, "status")
}

func (r *NamespaceClassReconciler) placeObject(obj *unstructured.Unstructured, namespace string) error {
	gvk := obj.GroupVersionKind()
	mapping, err := r.RESTMapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return fmt.Errorf("could not find resource %s: %w", gvk, err)
	}
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		obj.SetNamespace(namespace)
		return nil
	}
	original := obj.GetName()
	obj.SetNamespace("")
	obj.SetName(clusterScopedObjectName(namespace, original))
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[namespaceclassv1.SourceNamespaceAnnotation] = namespace
	annotations[namespaceclassv1.SourceNameAnnotation] = original
	obj.SetAnnotations(annotations)
	return nil
}

func stampManaged(obj *unstructured.Unstructured, className string) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[namespaceclassv1.ManagedLabel] = managedLabelValue
	obj.SetLabels(labels)

	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[namespaceclassv1.ClassAnnotation] = className
	obj.SetAnnotations(annotations)
}

func hasClusterScoped(objs []*unstructured.Unstructured) bool {
	for _, obj := range objs {
		if obj.GetNamespace() == "" {
			return true
		}
	}
	return false
}

func (r *NamespaceClassReconciler) applyAll(ctx context.Context, desired []*unstructured.Unstructured) error {
	for _, obj := range desired {
		if err := r.applyOne(ctx, obj); err != nil {
			return err
		}
	}
	return nil
}

func (r *NamespaceClassReconciler) applyOne(ctx context.Context, obj *unstructured.Unstructured) error {
	toApply := obj.DeepCopy()
	err := r.Apply(ctx, client.ApplyConfigurationFromUnstructured(toApply),
		client.FieldOwner(fieldManager), client.ForceOwnership)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to apply resource",
			"apiVersion", obj.GetAPIVersion(),
			"kind", obj.GetKind(),
			"namespace", obj.GetNamespace(),
			"name", obj.GetName())
		return err
	}
	logf.FromContext(ctx).V(1).Info("Applied resource",
		"apiVersion", obj.GetAPIVersion(),
		"kind", obj.GetKind(),
		"namespace", obj.GetNamespace(),
		"name", obj.GetName())
	return nil
}

func (r *NamespaceClassReconciler) prune(ctx context.Context, annotations map[string]string, desired []*unstructured.Unstructured) error {
	current, err := readInventory(annotations)
	if err != nil {
		return err
	}
	keep := make(map[string]struct{}, len(desired))
	for _, obj := range desired {
		keep[entryFromObject(obj).id()] = struct{}{}
	}
	for _, entry := range current {
		if _, ok := keep[entry.id()]; ok {
			continue
		}
		if err := r.deleteEntry(ctx, entry); err != nil {
			return err
		}
	}
	return nil
}

func (r *NamespaceClassReconciler) deleteEntry(ctx context.Context, entry inventoryEntry) error {
	log := logf.FromContext(ctx).WithValues(
		"apiVersion", entry.APIVersion,
		"kind", entry.Kind,
		"namespace", entry.Namespace,
		"name", entry.Name,
	)
	err := r.Delete(ctx, objectFromEntry(entry))
	if err == nil {
		log.Info("Deleted resource")
		return nil
	}
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return nil
	}
	log.Error(err, "Failed to delete resource")
	return err
}
