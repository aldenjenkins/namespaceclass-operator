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
	"encoding/json"
	"maps"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	namespaceclassv1 "github.com/aldenjenkins/namespaceclass-operator/api/v1"
)

const (
	portalConfigName   = "portal-config"
	webServiceAccount  = "web"
	fieldName          = "name"
	kindConfigMap      = "ConfigMap"
	kindServiceAccount = "ServiceAccount"
	kindClusterRole    = "ClusterRole"
	accessField        = "access"
	accessPublic       = "public"
	accessInternal     = "internal"
)

// namespaceClassCase is one reconciliation scenario.
// At most one of updated, newClass, clearLabel, deleteClass, and deleteNamespace may be set.
type namespaceClassCase struct {
	name      string
	namespace string
	class     string
	classes   []classSpec

	// before is the state that must hold after the initial sync and before the mutation.
	before []objectExpect

	// updated replaces the selected class resources when non-nil.
	updated []runtime.RawExtension
	// newClass changes the namespace's class label when non-empty.
	newClass        string
	clearLabel      bool
	deleteClass     bool
	deleteNamespace bool

	want   []objectExpect
	absent []objectID

	eventReason       string
	remain            bool
	clearInventory    bool
	namespaceDeleting bool
	noConfigMaps      bool
}

type classSpec struct {
	name      string
	resources []runtime.RawExtension
}

type objectID struct {
	kind string
	name string
}

func (id objectID) key() string {
	return id.kind + "/" + id.name
}

type objectExpect struct {
	objectID
	access            string
	classAnnotation   string
	sourceAnnotations bool
	sameUID           bool
}

var _ = Describe("NamespaceClass controller", func() {
	for _, tc := range namespaceClassCases() {
		It(tc.name, func() {
			runNamespaceClassCase(tc)
		})
	}
})

func namespaceClassCases() []namespaceClassCase {
	const publicCreate = "public-create"
	return []namespaceClassCase{{
		name:      "creates resources from the labeled class",
		namespace: "web-portal-create",
		class:     publicCreate,
		classes: []classSpec{{
			name: publicCreate,
			resources: []runtime.RawExtension{
				configMapManifest(portalConfigName, accessPublic),
				serviceAccountManifest(webServiceAccount),
			},
		}},
		want: []objectExpect{{
			objectID:        objectID{kind: kindConfigMap, name: portalConfigName},
			access:          accessPublic,
			classAnnotation: publicCreate,
		}, {
			objectID: objectID{kind: kindServiceAccount, name: webServiceAccount},
		}},
	}, {
		name:      "creates and deletes resources when the class changes",
		namespace: "web-portal-update",
		class:     "public-update",
		classes: []classSpec{{
			name: "public-update",
			resources: []runtime.RawExtension{
				configMapManifest(portalConfigName, accessPublic),
				serviceAccountManifest(webServiceAccount),
			},
		}},
		before: []objectExpect{{
			objectID: objectID{kind: kindConfigMap, name: portalConfigName},
			access:   accessPublic,
		}, {
			objectID: objectID{kind: kindServiceAccount, name: webServiceAccount},
		}},
		updated: []runtime.RawExtension{
			configMapManifest(portalConfigName, accessInternal),
			configMapManifest("extra", "yes"),
		},
		want: []objectExpect{{
			objectID: objectID{kind: kindConfigMap, name: portalConfigName},
			access:   accessInternal,
			sameUID:  true,
		}, {
			objectID: objectID{kind: kindConfigMap, name: "extra"},
		}},
		absent: []objectID{{kind: kindServiceAccount, name: webServiceAccount}},
	}, {
		name:      "replaces resources when the namespace switches class",
		namespace: "web-portal-switch",
		class:     "public-switch",
		classes: []classSpec{{
			name: "public-switch",
			resources: []runtime.RawExtension{
				configMapManifest("from-public", accessPublic),
			},
		}, {
			name: "internal-switch",
			resources: []runtime.RawExtension{
				configMapManifest("from-internal", accessInternal),
			},
		}},
		before: []objectExpect{{
			objectID: objectID{kind: kindConfigMap, name: "from-public"},
		}},
		newClass: "internal-switch",
		want: []objectExpect{{
			objectID: objectID{kind: kindConfigMap, name: "from-internal"},
		}},
		absent: []objectID{{kind: kindConfigMap, name: "from-public"}},
	}, {
		name:      "deletes resources when the class label is removed",
		namespace: "web-portal-clear",
		class:     "public-clear",
		classes: []classSpec{{
			name: "public-clear",
			resources: []runtime.RawExtension{
				configMapManifest(portalConfigName, accessPublic),
			},
		}},
		before: []objectExpect{{
			objectID: objectID{kind: kindConfigMap, name: portalConfigName},
		}},
		clearLabel:     true,
		absent:         []objectID{{kind: kindConfigMap, name: portalConfigName}},
		clearInventory: true,
	}, {
		name:      "leaves resources in place when the class is missing",
		namespace: "web-portal-missing",
		class:     "public-missing",
		classes: []classSpec{{
			name: "public-missing",
			resources: []runtime.RawExtension{
				configMapManifest(portalConfigName, accessPublic),
			},
		}},
		before: []objectExpect{{
			objectID: objectID{kind: kindConfigMap, name: portalConfigName},
		}},
		deleteClass: true,
		want: []objectExpect{{
			objectID: objectID{kind: kindConfigMap, name: portalConfigName},
		}},
		eventReason: eventReasonClassNotFound,
		remain:      true,
	}, {
		name:      "removes cluster-scoped resources when the namespace is deleted",
		namespace: "web-portal-cluster",
		class:     "cluster-scope",
		classes: []classSpec{{
			name: "cluster-scope",
			resources: []runtime.RawExtension{
				clusterRoleManifest("read-pods"),
			},
		}},
		before: []objectExpect{{
			objectID:          objectID{kind: kindClusterRole, name: "read-pods"},
			sourceAnnotations: true,
		}},
		deleteNamespace:   true,
		absent:            []objectID{{kind: kindClusterRole, name: "read-pods"}},
		namespaceDeleting: true,
	}, {
		name:      "does not apply a template that has no name",
		namespace: "web-portal-invalid",
		class:     "invalid-template",
		classes: []classSpec{{
			name: "invalid-template",
			resources: []runtime.RawExtension{
				resourceManifest("v1", kindConfigMap, map[string]any{}, nil),
			},
		}},
		eventReason:  eventReasonInvalidClass,
		noConfigMaps: true,
	}}
}

func runNamespaceClassCase(tc namespaceClassCase) {
	validateCase(tc)
	for _, spec := range tc.classes {
		createClass(spec.name, spec.resources...)
	}
	createNamespace(tc.namespace, tc.class)

	uids := observeBefore(tc)
	applyMutation(tc)
	Eventually(func(g Gomega) {
		expectState(g, tc, uids)
	}).Should(Succeed())
	if tc.remain {
		Consistently(func(g Gomega) {
			for _, want := range tc.want {
				getObject(g, tc.namespace, want.objectID)
			}
		}, 2*time.Second, 200*time.Millisecond).Should(Succeed())
	}
}

func validateCase(tc namespaceClassCase) {
	Expect(tc.name).NotTo(BeEmpty())
	Expect(tc.namespace).NotTo(BeEmpty())
	Expect(tc.class).NotTo(BeEmpty())
	Expect(tc.classes).NotTo(BeEmpty())

	mutations := tc.mutationCount()
	Expect(mutations).To(BeNumerically("<=", 1))
	if mutations > 0 {
		Expect(tc.before).NotTo(BeEmpty())
	}
	for _, want := range tc.before {
		expectKnownKind(want.objectID)
	}
	for _, want := range tc.want {
		expectKnownKind(want.objectID)
		if want.sameUID {
			Expect(hasObject(tc.before, want.objectID)).To(BeTrue())
		}
	}
	for _, id := range tc.absent {
		expectKnownKind(id)
	}
}

func expectKnownKind(id objectID) {
	_, ok := kindInfo(id.kind)
	Expect(ok).To(BeTrue())
}

func (tc namespaceClassCase) mutationCount() int {
	n := 0
	if tc.updated != nil {
		n++
	}
	if tc.newClass != "" {
		n++
	}
	if tc.clearLabel {
		n++
	}
	if tc.deleteClass {
		n++
	}
	if tc.deleteNamespace {
		n++
	}
	return n
}

func hasObject(objs []objectExpect, id objectID) bool {
	return slices.ContainsFunc(objs, func(obj objectExpect) bool {
		return obj.key() == id.key()
	})
}

func observeBefore(tc namespaceClassCase) map[string]types.UID {
	uids := map[string]types.UID{}
	if len(tc.before) == 0 {
		return uids
	}
	capture := map[string]bool{}
	for _, want := range tc.want {
		if want.sameUID {
			capture[want.key()] = true
		}
	}
	Eventually(func(g Gomega) {
		for _, want := range tc.before {
			obj := getObject(g, tc.namespace, want.objectID)
			expectFields(g, tc.namespace, obj, want)
			if capture[want.key()] {
				uids[want.key()] = obj.GetUID()
			}
		}
	}).Should(Succeed())
	return uids
}

func applyMutation(tc namespaceClassCase) {
	switch {
	case tc.updated != nil:
		fresh := &namespaceclassv1.NamespaceClass{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: tc.class}, fresh)).To(Succeed())
		fresh.Spec.Resources = tc.updated
		Expect(k8sClient.Update(ctx, fresh)).To(Succeed())
	case tc.newClass != "":
		fresh := &corev1.Namespace{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: tc.namespace}, fresh)).To(Succeed())
		fresh.Labels[namespaceclassv1.NamespaceLabel] = tc.newClass
		Expect(k8sClient.Update(ctx, fresh)).To(Succeed())
	case tc.clearLabel:
		fresh := &corev1.Namespace{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: tc.namespace}, fresh)).To(Succeed())
		delete(fresh.Labels, namespaceclassv1.NamespaceLabel)
		Expect(k8sClient.Update(ctx, fresh)).To(Succeed())
	case tc.deleteClass:
		Expect(k8sClient.Delete(ctx, &namespaceclassv1.NamespaceClass{
			ObjectMeta: metav1.ObjectMeta{Name: tc.class},
		})).To(Succeed())
	case tc.deleteNamespace:
		Expect(k8sClient.Delete(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: tc.namespace},
		})).To(Succeed())
	}
}

func expectState(g Gomega, tc namespaceClassCase, uids map[string]types.UID) {
	for _, want := range tc.want {
		obj := getObject(g, tc.namespace, want.objectID)
		expectFields(g, tc.namespace, obj, want)
		if want.sameUID {
			g.Expect(uids).To(HaveKey(want.key()))
			g.Expect(obj.GetUID()).To(Equal(uids[want.key()]))
		}
	}
	for _, id := range tc.absent {
		expectMissing(g, tc.namespace, id)
	}
	if tc.eventReason != "" {
		g.Expect(hasEvent(g, tc.namespace, tc.eventReason)).To(BeTrue())
	}
	if tc.clearInventory || tc.namespaceDeleting {
		current := &corev1.Namespace{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: tc.namespace}, current)).To(Succeed())
		if tc.clearInventory {
			g.Expect(current.Annotations).NotTo(HaveKey(namespaceclassv1.InventoryAnnotation))
		}
		if tc.namespaceDeleting {
			g.Expect(current.DeletionTimestamp.IsZero()).To(BeFalse())
			g.Expect(current.Finalizers).NotTo(ContainElement(namespaceclassv1.Finalizer))
		}
	}
	if tc.noConfigMaps {
		list := &corev1.ConfigMapList{}
		g.Expect(k8sClient.List(ctx, list, client.InNamespace(tc.namespace))).To(Succeed())
		g.Expect(list.Items).To(BeEmpty())
	}
}

func expectFields(g Gomega, namespace string, obj *unstructured.Unstructured, want objectExpect) {
	if want.access != "" {
		access, found, err := unstructured.NestedString(obj.Object, "data", accessField)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(found).To(BeTrue())
		g.Expect(access).To(Equal(want.access))
	}
	if want.classAnnotation != "" {
		g.Expect(obj.GetLabels()).To(HaveKeyWithValue(namespaceclassv1.ManagedLabel, managedLabelValue))
		g.Expect(obj.GetAnnotations()).To(HaveKeyWithValue(namespaceclassv1.ClassAnnotation, want.classAnnotation))
	}
	if want.sourceAnnotations {
		g.Expect(obj.GetAnnotations()).To(HaveKeyWithValue(namespaceclassv1.SourceNameAnnotation, want.name))
		g.Expect(obj.GetAnnotations()).To(HaveKeyWithValue(namespaceclassv1.SourceNamespaceAnnotation, namespace))
	}
}

type kindDesc struct {
	apiVersion    string
	clusterScoped bool
}

func kindInfo(kind string) (kindDesc, bool) {
	switch kind {
	case kindConfigMap, kindServiceAccount:
		return kindDesc{apiVersion: "v1"}, true
	case kindClusterRole:
		return kindDesc{apiVersion: "rbac.authorization.k8s.io/v1", clusterScoped: true}, true
	default:
		return kindDesc{}, false
	}
}

func objectRef(g Gomega, namespace string, id objectID) (*unstructured.Unstructured, types.NamespacedName) {
	info, ok := kindInfo(id.kind)
	g.Expect(ok).To(BeTrue())
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(info.apiVersion)
	obj.SetKind(id.kind)
	key := types.NamespacedName{Name: id.name}
	if info.clusterScoped {
		key.Name = clusterScopedObjectName(namespace, id.name)
	} else {
		key.Namespace = namespace
	}
	return obj, key
}

func getObject(g Gomega, namespace string, id objectID) *unstructured.Unstructured {
	obj, key := objectRef(g, namespace, id)
	g.Expect(k8sClient.Get(ctx, key, obj)).To(Succeed())
	return obj
}

func expectMissing(g Gomega, namespace string, id objectID) {
	obj, key := objectRef(g, namespace, id)
	err := k8sClient.Get(ctx, key, obj)
	g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
}

func createClass(name string, resources ...runtime.RawExtension) *namespaceclassv1.NamespaceClass {
	class := &namespaceclassv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: namespaceclassv1.NamespaceClassSpec{
			Resources: resources,
		},
	}
	Expect(k8sClient.Create(ctx, class)).To(Succeed())
	DeferCleanup(func() {
		err := k8sClient.Delete(ctx, class)
		Expect(client.IgnoreNotFound(err)).NotTo(HaveOccurred())
	})
	return class
}

func createNamespace(name, className string) *corev1.Namespace {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Labels: map[string]string{
				namespaceclassv1.NamespaceLabel: className,
			},
		},
	}
	Expect(k8sClient.Create(ctx, ns)).To(Succeed())
	DeferCleanup(func() {
		err := k8sClient.Delete(ctx, ns)
		Expect(client.IgnoreNotFound(err)).NotTo(HaveOccurred())
	})
	return ns
}

func hasEvent(g Gomega, namespace, reason string) bool {
	list := &eventsv1.EventList{}
	g.Expect(k8sClient.List(ctx, list)).To(Succeed())
	for i := range list.Items {
		event := &list.Items[i]
		if event.Reason == reason && event.Regarding.Name == namespace && event.Regarding.Kind == "Namespace" {
			return true
		}
	}
	return false
}

func manifest(obj map[string]any) runtime.RawExtension {
	raw, err := json.Marshal(obj)
	Expect(err).NotTo(HaveOccurred())
	return runtime.RawExtension{Raw: raw}
}

func configMapManifest(name, access string) runtime.RawExtension {
	return resourceManifest("v1", kindConfigMap, map[string]any{
		fieldName:   name,
		"namespace": "somewhere-else",
	}, map[string]any{"data": map[string]any{accessField: access}})
}

func serviceAccountManifest(name string) runtime.RawExtension {
	return resourceManifest("v1", kindServiceAccount, map[string]any{fieldName: name}, nil)
}

func clusterRoleManifest(name string) runtime.RawExtension {
	return resourceManifest("rbac.authorization.k8s.io/v1", kindClusterRole, map[string]any{fieldName: name}, map[string]any{
		"rules": []any{
			map[string]any{
				"apiGroups": []any{""},
				"resources": []any{"pods"},
				"verbs":     []any{"get"},
			},
		},
	})
}

func resourceManifest(apiVersion, kind string, metadata, fields map[string]any) runtime.RawExtension {
	obj := map[string]any{
		"apiVersion": apiVersion,
		"kind":       kind,
		"metadata":   metadata,
	}
	maps.Copy(obj, fields)
	return manifest(obj)
}
