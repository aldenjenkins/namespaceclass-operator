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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	namespaceclassv1 "github.com/aldenjenkins/namespaceclass-operator/api/v1"
)

const (
	fieldManager        = "namespaceclass-operator"
	managedLabelValue   = "true"
	requeueInterval     = time.Minute
	missingClassRequeue = 30 * time.Second

	eventReasonClassNotFound = "ClassNotFound"
	eventReasonInvalidClass  = "InvalidClass"
	eventReasonSynced        = "Synced"
	eventReasonCleared       = "Cleared"
	eventActionSync          = "Sync"
)

// NamespaceClassReconciler applies the NamespaceClass selected by a Namespace.
// The reconcile unit is the Namespace: creating it, changing its class label,
// and editing the class all run through the same apply-and-prune path.
type NamespaceClassReconciler struct {
	client.Client
	// APIReader reads Namespaces from the API server so annotation and finalizer
	// updates are not lost to a stale cache.
	APIReader  client.Reader
	RESTMapper meta.RESTMapper
	Recorder   recorder.EventRecorder
}

// +kubebuilder:rbac:groups=aldenjenkins.com,resources=namespaceclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=*,resources=*,verbs=get;list;watch;create;update;patch;delete

// Reconcile applies the class selected by the namespace label and deletes objects
// that are no longer part of that class. Prune runs only after every desired
// object is applied, so a failed update does not delete the previous set.
// A missing NamespaceClass leaves current objects in place.
func (r *NamespaceClassReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ns, err := r.getNamespace(ctx, req.Name)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !ns.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, ns)
	}
	if !namespaceTracked(ns) {
		return ctrl.Result{}, nil
	}

	className, desired, hold, err := r.loadDesired(ctx, ns)
	if err != nil {
		return ctrl.Result{}, err
	}
	if hold {
		return ctrl.Result{RequeueAfter: missingClassRequeue}, nil
	}

	if hasClusterScoped(desired) {
		if err := r.ensureFinalizer(ctx, ns.Name); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.applyAll(ctx, desired); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.prune(ctx, ns.Annotations, desired); err != nil {
		return ctrl.Result{}, err
	}
	changed, err := r.syncNamespace(ctx, ns.Name, desired)
	if err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		r.recordSync(ns, className)
	}
	if className == "" {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: requeueInterval}, nil
}

// loadDesired returns the objects the namespace should have. hold is set when
// the class is missing or its templates cannot be rendered. Callers must not
// prune in that case, so a typo or a bad manifest does not delete live objects.
func (r *NamespaceClassReconciler) loadDesired(ctx context.Context, ns *corev1.Namespace) (string, []*unstructured.Unstructured, bool, error) {
	className := ns.Labels[namespaceclassv1.NamespaceLabel]
	if className == "" {
		return "", nil, false, nil
	}

	class := &namespaceclassv1.NamespaceClass{}
	if err := r.apiReader().Get(ctx, types.NamespacedName{Name: className}, class); err != nil {
		if apierrors.IsNotFound(err) {
			logf.FromContext(ctx).Info("NamespaceClass was not found", "namespace", ns.Name, "class", className)
			r.event(ns, corev1.EventTypeWarning, eventReasonClassNotFound,
				"NamespaceClass %s was not found", className)
			return className, nil, true, nil
		}
		return className, nil, false, err
	}

	desired, err := r.renderResources(class, ns.Name)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to render NamespaceClass", "namespace", ns.Name, "class", className)
		r.event(ns, corev1.EventTypeWarning, eventReasonInvalidClass,
			"Could not render NamespaceClass %s: %v", className, err)
		return className, nil, true, nil
	}
	return className, desired, false, nil
}

func (r *NamespaceClassReconciler) finalize(ctx context.Context, ns *corev1.Namespace) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(ns, namespaceclassv1.Finalizer) {
		return ctrl.Result{}, nil
	}
	entries, err := readInventory(ns.Annotations)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, entry := range entries {
		if entry.Namespace != "" {
			continue
		}
		if err := r.deleteEntry(ctx, entry); err != nil {
			return ctrl.Result{}, err
		}
	}
	err = r.updateNamespace(ctx, ns.Name, func(current *corev1.Namespace) bool {
		return controllerutil.RemoveFinalizer(current, namespaceclassv1.Finalizer)
	})
	return ctrl.Result{}, err
}

func (r *NamespaceClassReconciler) ensureFinalizer(ctx context.Context, name string) error {
	return r.updateNamespace(ctx, name, func(ns *corev1.Namespace) bool {
		return controllerutil.AddFinalizer(ns, namespaceclassv1.Finalizer)
	})
}

func (r *NamespaceClassReconciler) syncNamespace(ctx context.Context, name string, desired []*unstructured.Unstructured) (bool, error) {
	encoded, err := encodeInventory(entriesFromObjects(desired))
	if err != nil {
		return false, err
	}
	wantFinalizer := hasClusterScoped(desired)
	var changed bool
	err = r.updateNamespace(ctx, name, func(ns *corev1.Namespace) bool {
		next := setAnnotation(ns, namespaceclassv1.InventoryAnnotation, encoded)
		if wantFinalizer {
			if controllerutil.AddFinalizer(ns, namespaceclassv1.Finalizer) {
				next = true
			}
		} else if controllerutil.RemoveFinalizer(ns, namespaceclassv1.Finalizer) {
			next = true
		}
		changed = next
		return next
	})
	return changed, err
}

func (r *NamespaceClassReconciler) updateNamespace(ctx context.Context, name string, mutate func(*corev1.Namespace) bool) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		fresh, err := r.getNamespace(ctx, name)
		if err != nil {
			return client.IgnoreNotFound(err)
		}
		if !mutate(fresh) {
			return nil
		}
		return r.Update(ctx, fresh)
	})
}

func (r *NamespaceClassReconciler) getNamespace(ctx context.Context, name string) (*corev1.Namespace, error) {
	ns := &corev1.Namespace{}
	if err := r.apiReader().Get(ctx, types.NamespacedName{Name: name}, ns); err != nil {
		return nil, err
	}
	return ns, nil
}

func (r *NamespaceClassReconciler) apiReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func setAnnotation(obj metav1.Object, key, value string) bool {
	annotations := obj.GetAnnotations()
	if value == "" {
		if _, ok := annotations[key]; !ok {
			return false
		}
		delete(annotations, key)
		if len(annotations) == 0 {
			obj.SetAnnotations(nil)
			return true
		}
		obj.SetAnnotations(annotations)
		return true
	}
	if annotations[key] == value {
		return false
	}
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[key] = value
	obj.SetAnnotations(annotations)
	return true
}

func (r *NamespaceClassReconciler) recordSync(ns *corev1.Namespace, className string) {
	if className == "" {
		r.event(ns, corev1.EventTypeNormal, eventReasonCleared, "Removed NamespaceClass resources")
		return
	}
	r.event(ns, corev1.EventTypeNormal, eventReasonSynced, "Synced NamespaceClass %s", className)
}

func (r *NamespaceClassReconciler) event(obj runtime.Object, eventType, reason, note string, args ...any) {
	if r.Recorder == nil {
		return
	}
	r.Recorder.Eventf(obj, nil, eventType, reason, eventActionSync, note, args...)
}

func namespaceTracked(obj client.Object) bool {
	if obj == nil {
		return false
	}
	if obj.GetLabels()[namespaceclassv1.NamespaceLabel] != "" {
		return true
	}
	if obj.GetAnnotations()[namespaceclassv1.InventoryAnnotation] != "" {
		return true
	}
	return controllerutil.ContainsFinalizer(obj, namespaceclassv1.Finalizer)
}

func (r *NamespaceClassReconciler) requestsForClass(ctx context.Context, obj client.Object) []reconcile.Request {
	if obj == nil {
		return nil
	}
	var namespaces corev1.NamespaceList
	if err := r.List(ctx, &namespaces, client.MatchingFields{namespaceclassv1.NamespaceLabel: obj.GetName()}); err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list Namespaces for NamespaceClass", "class", obj.GetName())
		return nil
	}
	requests := make([]reconcile.Request, 0, len(namespaces.Items))
	for i := range namespaces.Items {
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: namespaces.Items[i].Name},
		})
	}
	return requests
}

// SetupWithManager sets up the controller with the Manager.
func (r *NamespaceClassReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &corev1.Namespace{}, namespaceclassv1.NamespaceLabel, func(obj client.Object) []string {
		name := obj.GetLabels()[namespaceclassv1.NamespaceLabel]
		if name == "" {
			return nil
		}
		return []string{name}
	}); err != nil {
		return err
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Namespace{}, builder.WithPredicates(predicate.Funcs{
			CreateFunc: func(e event.CreateEvent) bool {
				return namespaceTracked(e.Object)
			},
			UpdateFunc: func(e event.UpdateEvent) bool {
				return namespaceTracked(e.ObjectNew) || namespaceTracked(e.ObjectOld)
			},
			DeleteFunc: func(e event.DeleteEvent) bool {
				return namespaceTracked(e.Object)
			},
			GenericFunc: func(e event.GenericEvent) bool {
				return namespaceTracked(e.Object)
			},
		})).
		Watches(&namespaceclassv1.NamespaceClass{}, handler.EnqueueRequestsFromMapFunc(r.requestsForClass)).
		Named("namespaceclass").
		Complete(r)
}
