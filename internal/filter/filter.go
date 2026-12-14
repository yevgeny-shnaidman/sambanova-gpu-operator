package filter

import (
	"context"
	"fmt"

	mcfgv1 "github.com/openshift/api/machineconfiguration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/constants"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/mcfg"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/utils"
)

const (
	currentMachineConfigAnnotation = "machineconfiguration.openshift.io/currentConfig"
	desiredMachineConfigAnnotation = "machineconfiguration.openshift.io/desiredConfig"
	machineConfigStateAnnotation   = "machineconfiguration.openshift.io/state"
	machineConfigStateDone         = "Done"
)

type Filter struct {
	client client.Client
}

func New(client client.Client) *Filter {
	return &Filter{
		client: client,
	}
}

type MachineConfigFilter struct {
	client        client.Reader
	machineConfig mcfg.MCFG
}

func NewMachineConfigFilter(kubeClient client.Reader, machineConfig mcfg.MCFG) *MachineConfigFilter {
	return &MachineConfigFilter{client: kubeClient, machineConfig: machineConfig}
}

func (f *Filter) GetNodePredicate() predicate.Predicate {
	return predicate.Or(
		predicate.LabelChangedPredicate{},
		predicate.Funcs{
			CreateFunc:  func(e event.CreateEvent) bool { return true },
			UpdateFunc:  func(e event.UpdateEvent) bool { return false },
			DeleteFunc:  func(e event.DeleteEvent) bool { return false },
			GenericFunc: func(e event.GenericEvent) bool { return false },
		},
	)
}

// AppliedMachineConfig returns the rendered config the machine config daemon
// reports as fully applied. An empty result means the node is still waiting.
func AppliedMachineConfig(node *corev1.Node) string {
	current := node.Annotations[currentMachineConfigAnnotation]
	if current == node.Annotations[desiredMachineConfigAnnotation] && node.Annotations[machineConfigStateAnnotation] == machineConfigStateDone {
		return current
	}
	return ""
}

// MachineConfigNodeEvents accepts updates that report completion of a rendered
// config. The event mapper checks the DeviceConfig's targets and expected render.
func MachineConfigNodeEvents() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldNode, oldOK := e.ObjectOld.(*corev1.Node)
			node, newOK := e.ObjectNew.(*corev1.Node)
			if !oldOK || !newOK {
				return false
			}
			render := AppliedMachineConfig(node)
			return render != "" && render != AppliedMachineConfig(oldNode)
		},
	}
}

// MachineConfigOwnerRequests routes events for cluster-scoped MCO objects to the
// DeviceConfig recorded in their ownership annotations.
func (f *MachineConfigFilter) MachineConfigOwnerRequests(_ context.Context, object client.Object) []reconcile.Request {
	key, ok := f.machineConfig.OwnerKey(object)
	if !ok {
		return nil
	}
	return []reconcile.Request{{NamespacedName: key}}
}

// MachineConfigNodeHandler routes only the new snapshot of a Node update.
func (f *MachineConfigFilter) MachineConfigNodeHandler() handler.EventHandler {
	return handler.Funcs{
		UpdateFunc: func(ctx context.Context, e event.UpdateEvent, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			node, ok := e.ObjectNew.(*corev1.Node)
			if !ok {
				return
			}
			for _, request := range f.FindDeviceConfigsForCompletedNode(ctx, node) {
				queue.Add(request)
			}
		},
	}
}

// FindDeviceConfigsForCompletedNode finds active DeviceConfigs that target the
// node and whose managed pool expects the exact render the node has applied.
func (f *MachineConfigFilter) FindDeviceConfigsForCompletedNode(ctx context.Context, node *corev1.Node) []reconcile.Request {
	render := AppliedMachineConfig(node)
	if render == "" {
		return nil
	}
	logger := ctrl.LoggerFrom(ctx).WithValues("node", node.Name)
	pools := &mcfgv1.MachineConfigPoolList{}
	if err := f.client.List(ctx, pools); err != nil {
		logger.Error(err, "list MachineConfigPools for node update")
		return nil
	}

	var requests []reconcile.Request
	for i := range pools.Items {
		pool := &pools.Items[i]
		if f.machineConfig.ExpectedRender(pool) != render {
			continue
		}
		key, ok := f.machineConfig.OwnerKey(pool)
		if !ok {
			continue
		}
		dc := &sambanovav1alpha1.DeviceConfig{}
		if err := f.client.Get(ctx, key, dc); err != nil {
			if !apierrors.IsNotFound(err) {
				logger.Error(err, "get DeviceConfig for node update", "deviceConfig", key)
			}
			continue
		}
		if !dc.DeletionTimestamp.IsZero() || !f.machineConfig.OwnedBy(pool, dc) || pool.Name != f.machineConfig.PoolName(dc) {
			continue
		}
		targets := f.machineConfig.TargetSelector(dc)
		if !targets.Matches(labels.Set(node.Labels)) {
			continue
		}
		requests = append(requests, reconcile.Request{NamespacedName: key})
	}
	return requests
}

func PodReadinessSelector() (labels.Selector, error) {
	requirement, err := labels.NewRequirement(constants.AppNameLabel, selection.In, []string{
		constants.SNDAppName, constants.DevicePluginAppName,
	})
	if err != nil {
		return nil, err
	}
	return labels.NewSelector().Add(*requirement), nil
}

func PodReadinessEvents() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			// Existing pods arrive as create events when the cache starts.
			pod, ok := e.Object.(*corev1.Pod)
			return ok && utils.PodReadinessComponent(pod) != "" &&
				(!pod.DeletionTimestamp.IsZero() || (pod.Spec.NodeName != "" && utils.PodReadyCondition(pod) != nil))
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldPod, oldOK := e.ObjectOld.(*corev1.Pod)
			pod, newOK := e.ObjectNew.(*corev1.Pod)
			if !oldOK || !newOK || utils.PodReadinessComponent(pod) == "" {
				return false
			}
			return utils.IsPodReady(oldPod) != utils.IsPodReady(pod) ||
				(oldPod.DeletionTimestamp.IsZero() && !pod.DeletionTimestamp.IsZero())
		},
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}

// FindDeviceConfigForNodeChange finds the modules that are affected by node changes that result
// in ModuleReconcilerNodePredicate predicate. First it find all the Module that can run on the node, based
// on the Modules' Selector field and on node's labels. Then, in case NMC for the node exists, it adds all the
// Modules already set in NMC ( in case they were not added in a previous step).
func (f *Filter) FindDeviceConfigForNodeChange(ctx context.Context, node client.Object) []reconcile.Request {
	logger := ctrl.LoggerFrom(ctx).WithValues("node", node.GetName())

	logger.Info("Listing all device configs")

	deviceConfigs := sambanovav1alpha1.DeviceConfigList{}

	err := f.client.List(ctx, &deviceConfigs)
	if err != nil {
		logger.Error(err, "could not list device configs")
		return nil
	}

	logger.Info("Listed device configs", "count", len(deviceConfigs.Items))
	nodeLabels := node.GetLabels()
	reqs := make([]reconcile.Request, 0)

	for _, deviceConfig := range deviceConfigs.Items {
		logger := logger.WithValues("device config name", deviceConfig.Name)

		logger.V(1).Info("Processing device config")
		match, err := isObjectSelectedByLabels(nodeLabels, deviceConfig.Spec.Selector)
		if err != nil {
			logger.Error(err, "could not determine if node is selected by device config", "node", node.GetName(), "device config", deviceConfig.Name)
			continue
		}
		if !match {
			logger.V(1).Info("Node labels do not match the device config's selector; skipping")
			continue
		}

		nsn := types.NamespacedName{Name: deviceConfig.Name, Namespace: deviceConfig.Namespace}
		reqs = append(reqs, reconcile.Request{NamespacedName: nsn})
	}

	logger.Info("Adding reconciliation requests", "count", len(reqs))
	logger.V(1).Info("New requests", "requests", reqs)

	return reqs
}

func isObjectSelectedByLabels(objectLabels map[string]string, selectorLabels map[string]string) (bool, error) {
	objectLabelsSet := labels.Set(objectLabels)
	sel := labels.NewSelector()

	for k, v := range selectorLabels {
		requirement, err := labels.NewRequirement(k, selection.Equals, []string{v})
		if err != nil {
			return false, fmt.Errorf("failed to create new label requirements: %v", err)
		}
		sel = sel.Add(*requirement)
	}

	return sel.Matches(objectLabelsSet), nil
}
