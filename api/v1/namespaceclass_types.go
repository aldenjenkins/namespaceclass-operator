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

package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

const (
	// NamespaceLabel on a Namespace selects the NamespaceClass to apply.
	// The value is the NamespaceClass metadata.name.
	NamespaceLabel = "namespaceclass.aldenjenkins.com/name"

	// ManagedLabel is set on every object this controller applies from a class.
	ManagedLabel = "namespaceclass.aldenjenkins.com/managed"

	// ClassAnnotation records the NamespaceClass that produced an object.
	ClassAnnotation = "namespaceclass.aldenjenkins.com/class"

	// InventoryAnnotation on a Namespace is a JSON list of objects this
	// controller applied there. Each entry is apiVersion, kind, namespace, and name.
	InventoryAnnotation = "namespaceclass.aldenjenkins.com/inventory"

	// SourceNamespaceAnnotation on a cluster-scoped object records the
	// namespace whose class created it.
	SourceNamespaceAnnotation = "namespaceclass.aldenjenkins.com/source-namespace"

	// SourceNameAnnotation on a cluster-scoped object records the metadata.name
	// from the class template, before the per-namespace name rewrite.
	SourceNameAnnotation = "namespaceclass.aldenjenkins.com/source-name"

	// Finalizer is placed on a Namespace while cluster-scoped objects from its
	// class still exist, so those objects are deleted with the namespace.
	Finalizer = "namespaceclass.aldenjenkins.com/finalizer"
)

// NamespaceClassSpec defines the objects created for each namespace of this class.
type NamespaceClassSpec struct {
	// resources are Kubernetes manifests applied to every namespace labeled
	// with this class. Namespaced objects are created in that namespace.
	// Cluster-scoped objects are given a name unique to the namespace.
	// Each entry requires apiVersion, kind, and metadata.name.
	// +listType=atomic
	// +optional
	Resources []runtime.RawExtension `json:"resources,omitempty"`
}

// NamespaceClassStatus defines the observed state of NamespaceClass.
type NamespaceClassStatus struct {
	// INSERT ADDITIONAL STATUS FIELD - define observed state of cluster
	// Important: Run "make" to regenerate code after modifying this file

	// For Kubernetes API conventions, see:
	// https://github.com/kubernetes/community/blob/master/contributors/devel/sig-architecture/api-conventions.md#typical-status-properties

	// conditions represent the current state of the NamespaceClass resource.
	// Each condition has a unique type and reflects the status of a specific aspect of the resource.
	//
	// Standard condition types include:
	// - "Available": the resource is fully functional
	// - "Progressing": the resource is being created or updated
	// - "Degraded": the resource failed to reach or maintain its desired state
	//
	// The status of each condition is one of True, False, or Unknown.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=nsclass

// NamespaceClass defines objects to create in namespaces that opt into the class
// with the namespaceclass.aldenjenkins.com/name label. Editing the class updates those
// namespaces. Changing the label moves a namespace from one class to another.
type NamespaceClass struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of NamespaceClass
	// +required
	Spec NamespaceClassSpec `json:"spec"`

	// status defines the observed state of NamespaceClass
	// +optional
	Status NamespaceClassStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// NamespaceClassList contains a list of NamespaceClass
type NamespaceClassList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []NamespaceClass `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &NamespaceClass{}, &NamespaceClassList{})
		return nil
	})
}
