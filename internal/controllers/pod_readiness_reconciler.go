package controllers

import (
	"context"
	"fmt"

	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/constants"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/filter"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/utils"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const PodReadinessReconcilerName = "PodReadinessReconciler"

type PodReadinessReconciler struct {
	client client.Client
}

func NewPodReadinessReconciler(kubeClient client.Client) *PodReadinessReconciler {
	return &PodReadinessReconciler{client: kubeClient}
}

func (r *PodReadinessReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Pod{}, builder.WithPredicates(filter.PodReadinessEvents())).
		Named(PodReadinessReconcilerName).
		Complete(reconcile.AsReconciler[*corev1.Pod](mgr.GetClient(), r))
}

//+kubebuilder:rbac:groups=core,resources=pods,verbs=get;list;watch;patch

func (r *PodReadinessReconciler) Reconcile(ctx context.Context, pod *corev1.Pod) (ctrl.Result, error) {
	deleting := !pod.DeletionTimestamp.IsZero()
	nodeName := pod.Spec.NodeName
	if nodeName != "" {
		var node corev1.Node
		err := r.client.Get(ctx, client.ObjectKey{Name: nodeName}, &node)
		if err != nil {
			if !k8serrors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("get node %s: %w", nodeName, err)
			}
			// The node is gone, so a terminating pod can be finalized.
		} else {
			configName := pod.Labels[constants.AppInstanceLabel]
			component := utils.PodReadinessComponent(pod)
			key := fmt.Sprintf("rdu.operator.sambanova.com/%s.%s.%s.ready", pod.Namespace, configName, component)
			if !deleting && utils.IsPodReady(pod) {
				err = r.addNodeLabel(ctx, &node, key)
			} else {
				err = r.deleteNodeLabel(ctx, &node, key)
			}
			if err != nil {
				return ctrl.Result{}, err
			}
		}
	}

	if deleting && controllerutil.ContainsFinalizer(pod, constants.PodReadinessFinalizer) {
		updated := pod.DeepCopy()
		controllerutil.RemoveFinalizer(updated, constants.PodReadinessFinalizer)
		patch := client.MergeFromWithOptions(pod, client.MergeFromWithOptimisticLock{})
		if err := client.IgnoreNotFound(r.client.Patch(ctx, updated, patch)); err != nil {
			return ctrl.Result{}, fmt.Errorf("remove readiness finalizer from pod %s: %w", client.ObjectKeyFromObject(pod), err)
		}
	}

	return ctrl.Result{}, nil
}

func (r *PodReadinessReconciler) addNodeLabel(ctx context.Context, node *corev1.Node, key string) error {
	if _, labeled := node.Labels[key]; labeled {
		return nil
	}

	updated := node.DeepCopy()
	if updated.Labels == nil {
		updated.Labels = make(map[string]string)
	}
	updated.Labels[key] = ""

	patch := client.MergeFromWithOptions(node, client.MergeFromWithOptimisticLock{})
	if err := client.IgnoreNotFound(r.client.Patch(ctx, updated, patch)); err != nil {
		return fmt.Errorf("add readiness label %s to node %s: %w", key, node.Name, err)
	}
	return nil
}

func (r *PodReadinessReconciler) deleteNodeLabel(ctx context.Context, node *corev1.Node, key string) error {
	if _, labeled := node.Labels[key]; !labeled {
		return nil
	}

	updated := node.DeepCopy()
	delete(updated.Labels, key)

	patch := client.MergeFromWithOptions(node, client.MergeFromWithOptimisticLock{})
	if err := client.IgnoreNotFound(r.client.Patch(ctx, updated, patch)); err != nil {
		return fmt.Errorf("remove readiness label %s from node %s: %w", key, node.Name, err)
	}
	return nil
}
