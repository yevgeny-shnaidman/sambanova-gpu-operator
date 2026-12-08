/*
Copyright 2022.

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

package controllers

import (
	"context"
	"fmt"
	"time"

	kmmv1beta1 "github.com/rh-ecosystem-edge/kernel-module-management/api/v1beta1"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/daemonset"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/filter"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/kmmmodule"

	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/upgrade"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	DeviceConfigReconcilerName = "DriverAndPluginReconciler"
	deviceConfigFinalizer      = "sambanova.node.kubernetes.io/deviceconfig-finalizer"
)

// ModuleReconciler reconciles a Module object
type DeviceConfigReconciler struct {
	helper deviceConfigReconcilerHelperAPI
	filter *filter.Filter
}

func NewDeviceConfigReconciler(
	client client.Client,
	kmmHandler kmmmodule.KMMModuleAPI,
	daemonSetHandler daemonset.DaemonSetAPI,
	upgradeHandler upgrade.UpgradeAPI,
	filter *filter.Filter,
	scheme *runtime.Scheme) *DeviceConfigReconciler {
	helper := newDeviceConfigReconcilerHelper(client, kmmHandler, daemonSetHandler, upgradeHandler, scheme)
	return &DeviceConfigReconciler{
		helper: helper,
		filter: filter,
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *DeviceConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&sambanovav1alpha1.DeviceConfig{}).
		Owns(&kmmv1beta1.Module{}).
		Owns(&appsv1.DaemonSet{}).
		Watches(
			&corev1.Node{},
			handler.EnqueueRequestsFromMapFunc(r.filter.FindDeviceConfigForNodeChange),
			builder.WithPredicates(r.filter.GetNodePredicate()),
		).
		Named(DeviceConfigReconcilerName).
		Complete(
			reconcile.AsReconciler[*sambanovav1alpha1.DeviceConfig](mgr.GetClient(), r),
		)
}

//+kubebuilder:rbac:groups=sigs.x-k8s.io,resources=deviceconfigs,verbs=get;list;watch;create;patch;update
//+kubebuilder:rbac:groups=kmm.sigs.x-k8s.io,resources=modules,verbs=get;list;watch;create;patch;update;delete
//+kubebuilder:rbac:groups=sigs.x-k8s.io,resources=deviceconfigs/finalizers,verbs=update
//+kubebuilder:rbac:groups=kmm.sigs.x-k8s.io,resources=modules/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=core,resources=configmaps,verbs=create;delete;get;list;patch;watch;create
//+kubebuilder:rbac:groups=apps,resources=daemonsets,verbs=create;delete;get;list;patch;watch
//+kubebuilder:rbac:groups=core,resources=pods,verbs=get;list;watch
//+kubebuilder:rbac:groups=core,resources=nodes,verbs=get;list;watch;patch

func (r *DeviceConfigReconciler) Reconcile(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) (ctrl.Result, error) {
	res := ctrl.Result{}

	logger := log.FromContext(ctx).WithValues("DeviceConfig namespace", devConfig.Namespace, "DeviceConfig name", devConfig.Name)

	if devConfig.GetDeletionTimestamp() != nil {
		res, err := r.helper.finalizeDeviceConfig(ctx, devConfig)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to finalize DeviceConfig: %w", err)
		}
		return res, nil
	}

	err := r.helper.setFinalizer(ctx, devConfig)
	if err != nil {
		return res, fmt.Errorf("failed to set finalizer for DeviceConfig: %v", err)
	}

	logger.Info("start build configmap reconciliation")
	err = r.helper.handleBuildConfigMap(ctx, devConfig)
	if err != nil {
		return res, fmt.Errorf("failed to handle build ConfigMap for DeviceConfig: %v", err)
	}

	logger.Info("start KMM reconciliation")
	err = r.helper.handleKMMModule(ctx, devConfig)
	if err != nil {
		return res, fmt.Errorf("failed to handle KMM module for DeviceConfig: %v", err)
	}

	logger.Info("start SND DaemonSet reconciliation")
	err = r.helper.handleSNDDaemonSet(ctx, devConfig)
	if err != nil {
		return res, fmt.Errorf("failed to handle SND DaemonSet for DeviceConfig: %w", err)
	}

	logger.Info("start device plugin DaemonSet reconciliation")
	err = r.helper.handleDevicePluginDaemonSet(ctx, devConfig)
	if err != nil {
		return res, fmt.Errorf("failed to handle device plugin DaemonSet for DeviceConfig: %w", err)
	}
	/*
		logger.Info("start rolling upgrade reconciliation")
		err = r.helper.handleModuleVersionUpgrade(ctx, devConfig)
		if err != nil {
			return res, fmt.Errorf("failed to handle KMM module version upgrade for DeviceConfig: %v", err)
		}
	*/

	return res, nil
}

//go:generate mockgen -source=device_config_reconciler.go -package=controllers -destination=mock_device_config_reconciler.go deviceConfigReconcilerHelperAPI
type deviceConfigReconcilerHelperAPI interface {
	finalizeDeviceConfig(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) (ctrl.Result, error)
	setFinalizer(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error
	handleKMMModule(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error
	handleSNDDaemonSet(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error
	handleDevicePluginDaemonSet(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error
	handleModuleVersionUpgrade(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error
	handleBuildConfigMap(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error
}

type deviceConfigReconcilerHelper struct {
	client           client.Client
	kmmHandler       kmmmodule.KMMModuleAPI
	daemonSetHandler daemonset.DaemonSetAPI
	upgradeHandler   upgrade.UpgradeAPI

	scheme *runtime.Scheme
}

func newDeviceConfigReconcilerHelper(client client.Client,
	kmmHandler kmmmodule.KMMModuleAPI,
	daemonSetHandler daemonset.DaemonSetAPI,
	upgradeHandler upgrade.UpgradeAPI,

	scheme *runtime.Scheme) deviceConfigReconcilerHelperAPI {
	return &deviceConfigReconcilerHelper{
		client:           client,
		kmmHandler:       kmmHandler,
		daemonSetHandler: daemonSetHandler,
		upgradeHandler:   upgradeHandler,

		scheme: scheme,
	}
}

func (dcrh *deviceConfigReconcilerHelper) setFinalizer(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error {
	if controllerutil.ContainsFinalizer(devConfig, deviceConfigFinalizer) {
		return nil
	}

	devConfigCopy := devConfig.DeepCopy()
	controllerutil.AddFinalizer(devConfig, deviceConfigFinalizer)
	return dcrh.client.Patch(ctx, devConfig, client.MergeFrom(devConfigCopy))
}

func (dcrh *deviceConfigReconcilerHelper) finalizeDeviceConfig(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) (ctrl.Result, error) {
	sndKey := client.ObjectKey{Namespace: devConfig.Namespace, Name: getSNDDaemonSetName(devConfig)}
	done, result, err := dcrh.finalizeDaemonSet(ctx, sndKey, daemonset.SNDPodLabels(devConfig.Name))
	if err != nil || !done {
		return result, err
	}

	pluginKey := client.ObjectKey{Namespace: devConfig.Namespace, Name: getDevicePluginDaemonSetName(devConfig)}
	done, result, err = dcrh.finalizeDaemonSet(ctx, pluginKey, daemonset.DevicePluginPodLabels(devConfig.Name))
	if err != nil || !done {
		return result, err
	}

	logger := log.FromContext(ctx)
	mod := &kmmv1beta1.Module{}
	moduleKey := client.ObjectKeyFromObject(devConfig)
	if err := dcrh.client.Get(ctx, moduleKey, mod); err == nil {
		logger.Info("deleting KMM Module", "module", moduleKey)
		if err := dcrh.client.Delete(ctx, mod, client.Preconditions{UID: &mod.UID}); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, fmt.Errorf("delete KMM Module %s: %w", moduleKey, err)
		}
		return ctrl.Result{}, nil
	} else if !k8serrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("get KMM Module %s: %w", moduleKey, err)
	}

	logger.Info("removing DeviceConfig finalizer", "deviceConfig", moduleKey)
	updated := devConfig.DeepCopy()
	controllerutil.RemoveFinalizer(updated, deviceConfigFinalizer)
	patch := client.MergeFromWithOptions(devConfig, client.MergeFromWithOptimisticLock{})
	return ctrl.Result{}, client.IgnoreNotFound(dcrh.client.Patch(ctx, updated, patch))
}

// finalizeDaemonSet reports completion after the DaemonSet and its pods are gone.
func (dcrh *deviceConfigReconcilerHelper) finalizeDaemonSet(
	ctx context.Context,
	key client.ObjectKey,
	podLabels client.MatchingLabels,
) (done bool, result ctrl.Result, err error) {
	ds := &appsv1.DaemonSet{}
	if err := dcrh.client.Get(ctx, key, ds); err == nil {
		log.FromContext(ctx).Info("deleting DaemonSet", "daemonSet", key)
		err := dcrh.client.Delete(ctx, ds,
			client.PropagationPolicy(metav1.DeletePropagationForeground),
			client.Preconditions{UID: &ds.UID},
		)
		if client.IgnoreNotFound(err) != nil {
			return false, ctrl.Result{}, fmt.Errorf("delete DaemonSet %s: %w", key, err)
		}
		// The owned DaemonSet watch will requeue the DeviceConfig on deletion.
		return false, ctrl.Result{}, nil
	} else if !k8serrors.IsNotFound(err) {
		return false, ctrl.Result{}, fmt.Errorf("get DaemonSet %s: %w", key, err)
	}

	// A background deletion can leave pods behind after the DaemonSet is gone.
	pods := &corev1.PodList{}
	if err := dcrh.client.List(ctx, pods, client.InNamespace(key.Namespace), podLabels); err != nil {
		return false, ctrl.Result{}, fmt.Errorf("list pods for DaemonSet %s: %w", key, err)
	}
	if len(pods.Items) != 0 {
		return false, ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	return true, ctrl.Result{}, nil
}

func (dcrh *deviceConfigReconcilerHelper) handleBuildConfigMap(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error {
	buildDockerfileCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: devConfig.Namespace,
			Name:      getDockerfileCMName(devConfig),
		},
	}

	logger := log.FromContext(ctx)
	opRes, err := controllerutil.CreateOrPatch(ctx, dcrh.client, buildDockerfileCM, func() error {
		return dcrh.kmmHandler.SetBuildConfigMapAsDesired(buildDockerfileCM, devConfig)
	})

	if err == nil {
		logger.Info("Reconciled KMM build dockerfile ConfigMap", "name", buildDockerfileCM.Name, "result", opRes)
	}

	return err
}

func (dcrh *deviceConfigReconcilerHelper) handleKMMModule(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error {
	kmmMod := &kmmv1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: devConfig.Namespace,
			Name:      devConfig.Name,
		},
	}
	logger := log.FromContext(ctx)
	opRes, err := controllerutil.CreateOrPatch(ctx, dcrh.client, kmmMod, func() error {
		return dcrh.kmmHandler.SetKMMModuleAsDesired(kmmMod, devConfig)
	})

	if err == nil {
		logger.Info("Reconciled KMM Module", "name", kmmMod.Name, "result", opRes)
	}

	return err

}

func (dcrh *deviceConfigReconcilerHelper) handleSNDDaemonSet(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error {
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: devConfig.Namespace,
			Name:      getSNDDaemonSetName(devConfig),
		},
	}
	opRes, err := controllerutil.CreateOrPatch(ctx, dcrh.client, ds, func() error {
		return dcrh.daemonSetHandler.SetSNDDaemonSetAsDesired(ds, devConfig)
	})
	if err == nil {
		log.FromContext(ctx).Info("Reconciled SND DaemonSet", "name", ds.Name, "result", opRes)
	}
	return err
}

func (dcrh *deviceConfigReconcilerHelper) handleDevicePluginDaemonSet(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error {
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: devConfig.Namespace,
			Name:      getDevicePluginDaemonSetName(devConfig),
		},
	}
	opRes, err := controllerutil.CreateOrPatch(ctx, dcrh.client, ds, func() error {
		return dcrh.daemonSetHandler.SetDevicePluginDaemonSetAsDesired(ds, devConfig)
	})
	if err == nil {
		log.FromContext(ctx).Info("Reconciled device plugin DaemonSet", "name", ds.Name, "result", opRes)
	}
	return err
}

func (dcrh *deviceConfigReconcilerHelper) handleModuleVersionUpgrade(ctx context.Context, devConfig *sambanovav1alpha1.DeviceConfig) error {
	// check if rolling upgrade should be supported
	if devConfig.Spec.DriverVersion == "" {
		return nil
	}
	logger := log.FromContext(ctx)
	targetedNodes, err := dcrh.upgradeHandler.GetTargetedNodes(ctx, devConfig)
	if err != nil {
		return fmt.Errorf("failed to get nodes targeted by the DeviceConfig %s/%s: %v", devConfig.Namespace, devConfig.Name, err)
	}

	logger.Info("targeted nodes for rolling upgrade", "num nodes", len(targetedNodes))

	node := dcrh.upgradeHandler.GetUpgradedNode(ctx, devConfig, targetedNodes)

	err = dcrh.upgradeHandler.UncordonUpgradedNode(ctx, node)
	if err != nil {
		return fmt.Errorf("failed to finzalize upgraded nodes for DeviceConfig %s/%s: %v", devConfig.Namespace, devConfig.Name, err)
	}

	node = dcrh.upgradeHandler.GetNodeForUpgrade(ctx, devConfig, targetedNodes)

	err = dcrh.upgradeHandler.CordonNodeForUpgrade(ctx, devConfig, node)
	if err != nil {
		return fmt.Errorf("failed to cordon node %s for DeviceConfig %s/%s: %v", node.Name, devConfig.Namespace, devConfig.Name, err)
	}

	return dcrh.upgradeHandler.KickoffUpgrade(ctx, devConfig, node)
}

func getDockerfileCMName(devConfig *sambanovav1alpha1.DeviceConfig) string {
	return "dockerfile-" + devConfig.Name
}

func getSNDDaemonSetName(devConfig *sambanovav1alpha1.DeviceConfig) string {
	return "snd-" + devConfig.Name
}

func getDevicePluginDaemonSetName(devConfig *sambanovav1alpha1.DeviceConfig) string {
	return "device-plugin-" + devConfig.Name
}
