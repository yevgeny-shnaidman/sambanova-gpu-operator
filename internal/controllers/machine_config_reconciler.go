package controllers

import (
	"context"
	"fmt"

	mcfgv1 "github.com/openshift/api/machineconfiguration/v1"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/filter"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/mcfg"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/utils"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	MachineConfigReconcilerName = "machine-config"
	machineConfigFinalizer      = "rdu.operator.sambanova.com/machine-config"
)

type MachineConfigReconciler struct {
	helper machineConfigReconcilerHelperAPI
	filter *filter.MachineConfigFilter
}

func NewMachineConfigReconciler(kubeClient client.Client, machineConfig mcfg.MCFG) *MachineConfigReconciler {
	return &MachineConfigReconciler{
		helper: &machineConfigReconcilerHelper{client: kubeClient, machineConfig: machineConfig},
		filter: filter.NewMachineConfigFilter(kubeClient, machineConfig),
	}
}

func (r *MachineConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mcfgv1.Install(mgr.GetScheme()); err != nil {
		return fmt.Errorf("register MachineConfig API types: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		Named(MachineConfigReconcilerName).
		For(&sambanovav1alpha1.DeviceConfig{}).
		Watches(&mcfgv1.MachineConfigPool{}, handler.EnqueueRequestsFromMapFunc(r.filter.MachineConfigOwnerRequests)).
		Watches(&mcfgv1.MachineConfig{}, handler.EnqueueRequestsFromMapFunc(r.filter.MachineConfigOwnerRequests)).
		Watches(&corev1.Node{}, r.filter.MachineConfigNodeHandler(), builder.WithPredicates(filter.MachineConfigNodeEvents())).
		Complete(reconcile.AsReconciler[*sambanovav1alpha1.DeviceConfig](mgr.GetClient(), r))
}

//+kubebuilder:rbac:groups=machineconfiguration.openshift.io,resources=machineconfigs;machineconfigpools,verbs=get;list;watch;create;patch

func (r *MachineConfigReconciler) Reconcile(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) (ctrl.Result, error) {
	if !dc.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.helper.finalizeDeviceConfig(ctx, dc)
	}

	if err := r.helper.setFinalizer(ctx, dc); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.helper.handleMachineConfig(ctx, dc); err != nil {
		return ctrl.Result{}, err
	}
	pool, err := r.helper.handleMachineConfigPool(ctx, dc)
	if err != nil {
		return ctrl.Result{}, err
	}

	render := r.helper.expectedRender(pool)
	if render == "" {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{}, r.helper.syncReadyLabels(ctx, dc, render)
}

type machineConfigReconcilerHelperAPI interface {
	finalizeDeviceConfig(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) error
	setFinalizer(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) error
	handleMachineConfig(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) error
	handleMachineConfigPool(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) (*mcfgv1.MachineConfigPool, error)
	expectedRender(pool *mcfgv1.MachineConfigPool) string
	syncReadyLabels(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig, render string) error
}

type machineConfigReconcilerHelper struct {
	client        client.Client
	machineConfig mcfg.MCFG
}

func (h *machineConfigReconcilerHelper) setFinalizer(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error {
	if controllerutil.ContainsFinalizer(devConfig, machineConfigFinalizer) {
		return nil
	}
	devConfigCopy := devConfig.DeepCopy()
	controllerutil.AddFinalizer(devConfig, machineConfigFinalizer)
	return h.client.Patch(ctx, devConfig, client.MergeFromWithOptions(devConfigCopy, client.MergeFromWithOptimisticLock{}))
}

func (h *machineConfigReconcilerHelper) handleMachineConfig(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) error {
	mc := &mcfgv1.MachineConfig{ObjectMeta: metav1.ObjectMeta{Name: h.machineConfig.Name(dc)}}
	_, err := controllerutil.CreateOrPatch(ctx, h.client, mc, func() error {
		return h.machineConfig.SetMachineConfigAsDesired(mc, dc)
	})
	if err != nil {
		return fmt.Errorf("reconcile MachineConfig %s: %w", mc.GetName(), err)
	}
	return nil
}

func (h *machineConfigReconcilerHelper) handleMachineConfigPool(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) (*mcfgv1.MachineConfigPool, error) {
	pool := &mcfgv1.MachineConfigPool{ObjectMeta: metav1.ObjectMeta{Name: h.machineConfig.PoolName(dc)}}
	_, err := controllerutil.CreateOrPatch(ctx, h.client, pool, func() error {
		return h.machineConfig.SetMachineConfigPoolAsDesired(pool, dc)
	})
	if err != nil {
		return nil, fmt.Errorf("reconcile MachineConfigPool %s: %w", pool.GetName(), err)
	}
	return pool, nil
}

func (h *machineConfigReconcilerHelper) expectedRender(pool *mcfgv1.MachineConfigPool) string {
	return h.machineConfig.ExpectedRender(pool)
}

func (h *machineConfigReconcilerHelper) syncReadyLabels(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig, render string) error {
	targets := h.machineConfig.TargetSelector(dc)
	nodes := &corev1.NodeList{}
	if err := h.client.List(ctx, nodes, client.MatchingLabelsSelector{Selector: targets}); err != nil {
		return fmt.Errorf("list MachineConfigPool target nodes: %w", err)
	}
	key := utils.MachineConfigReadyLabel(dc.UID)
	ready := make(map[string]struct{})
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if filter.AppliedMachineConfig(node) == render {
			if err := h.patchReadyLabel(ctx, node, key, true); err != nil {
				return err
			}
			ready[node.Name] = struct{}{}
		}
	}
	labeled := &corev1.NodeList{}
	selector, err := labels.Parse(key)
	if err != nil {
		return err
	}
	if err := h.client.List(ctx, labeled, client.MatchingLabelsSelector{Selector: selector}); err != nil {
		return fmt.Errorf("list nodes labeled for DeviceConfig %s: %w", client.ObjectKeyFromObject(dc), err)
	}
	for i := range labeled.Items {
		node := &labeled.Items[i]
		if _, ok := ready[node.Name]; !ok {
			if err := h.patchReadyLabel(ctx, node, key, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *machineConfigReconcilerHelper) patchReadyLabel(ctx context.Context, node *corev1.Node, key string, ready bool) error {
	value, exists := node.Labels[key]
	if (ready && value == "true") || (!ready && !exists) {
		return nil
	}
	updated := node.DeepCopy()
	if ready {
		if updated.Labels == nil {
			updated.Labels = make(map[string]string)
		}
		updated.Labels[key] = "true"
	} else {
		delete(updated.Labels, key)
	}
	if err := client.IgnoreNotFound(h.client.Patch(ctx, updated, client.MergeFromWithOptions(node, client.MergeFromWithOptimisticLock{}))); err != nil {
		return fmt.Errorf("patch MachineConfig readiness label on node %s: %w", node.Name, err)
	}
	return nil
}

func (h *machineConfigReconcilerHelper) finalizeDeviceConfig(ctx context.Context, dc *sambanovav1alpha1.DeviceConfig) error {
	// Keep the machine configuration and node labels in place on DeviceConfig deletion.
	updated := dc.DeepCopy()
	if !controllerutil.RemoveFinalizer(updated, machineConfigFinalizer) {
		return nil
	}
	patch := client.MergeFromWithOptions(dc, client.MergeFromWithOptimisticLock{})
	return client.IgnoreNotFound(h.client.Patch(ctx, updated, patch))
}
