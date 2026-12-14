package mcfg

import (
	"fmt"
	"maps"
	"slices"

	mcfgv1 "github.com/openshift/api/machineconfiguration/v1"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	OwnerNameAnnotation      = "rdu.operator.sambanova.com/device-config-name"
	OwnerNamespaceAnnotation = "rdu.operator.sambanova.com/device-config-namespace"
	workerRoleLabel          = "node-role.kubernetes.io/worker"
	masterRoleLabel          = "node-role.kubernetes.io/master"
	controlPlaneRoleLabel    = "node-role.kubernetes.io/control-plane"
)

// hugepages applies to the page size selected by the preceding hugepagesz argument.
var sambaNovaKernelArguments = []string{"default_hugepagesz=1G", "hugepagesz=1G", "hugepages=0:2"}

// MCFG provides the MachineConfig operations used by reconciliation and watch filtering.
//
//go:generate mockgen -source=mcfg.go -package=mock -destination=mock/mock_mcfg.go MCFG
type MCFG interface {
	PoolName(dc *sambanovav1alpha1.DeviceConfig) string
	Name(dc *sambanovav1alpha1.DeviceConfig) string
	SetMachineConfigAsDesired(mc *mcfgv1.MachineConfig, dc *sambanovav1alpha1.DeviceConfig) error
	SetMachineConfigPoolAsDesired(pool *mcfgv1.MachineConfigPool, dc *sambanovav1alpha1.DeviceConfig) error
	TargetSelector(dc *sambanovav1alpha1.DeviceConfig) labels.Selector
	OwnedBy(object client.Object, dc *sambanovav1alpha1.DeviceConfig) bool
	OwnerKey(object client.Object) (client.ObjectKey, bool)
	ExpectedRender(pool *mcfgv1.MachineConfigPool) string
}

type mcfg struct{}

// New returns the SambaNova MachineConfig implementation.
func New() MCFG {
	return &mcfg{}
}

func (m *mcfg) PoolName(dc *sambanovav1alpha1.DeviceConfig) string {
	return "sambanova-" + string(dc.UID)
}

func (m *mcfg) Name(dc *sambanovav1alpha1.DeviceConfig) string {
	return "99-" + m.PoolName(dc) + "-kernel-args"
}

func (m *mcfg) SetMachineConfigAsDesired(mc *mcfgv1.MachineConfig, dc *sambanovav1alpha1.DeviceConfig) error {
	if err := m.setOwner(mc, dc); err != nil {
		return err
	}
	if mc.Labels == nil {
		mc.Labels = make(map[string]string)
	}
	mc.Labels[mcfgv1.MachineConfigRoleLabelKey] = m.PoolName(dc)
	mc.Spec.KernelArguments = slices.Clone(sambaNovaKernelArguments)
	return nil
}

func (m *mcfg) SetMachineConfigPoolAsDesired(pool *mcfgv1.MachineConfigPool, dc *sambanovav1alpha1.DeviceConfig) error {
	if err := m.setOwner(pool, dc); err != nil {
		return err
	}
	pool.Spec.MachineConfigSelector = &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
		Key: mcfgv1.MachineConfigRoleLabelKey, Operator: metav1.LabelSelectorOpIn, Values: []string{"worker", m.PoolName(dc)},
	}}}
	pool.Spec.NodeSelector = m.nodeSelector(dc)
	return nil
}

func (m *mcfg) nodeSelector(dc *sambanovav1alpha1.DeviceConfig) *metav1.LabelSelector {
	return &metav1.LabelSelector{
		MatchLabels: maps.Clone(dc.Spec.Selector),
		MatchExpressions: []metav1.LabelSelectorRequirement{
			{Key: workerRoleLabel, Operator: metav1.LabelSelectorOpExists},
			{Key: masterRoleLabel, Operator: metav1.LabelSelectorOpDoesNotExist},
			{Key: controlPlaneRoleLabel, Operator: metav1.LabelSelectorOpDoesNotExist},
		},
	}
}

func (m *mcfg) TargetSelector(dc *sambanovav1alpha1.DeviceConfig) labels.Selector {
	// DeviceConfig admission is responsible for validating spec.selector.
	targets, _ := metav1.LabelSelectorAsSelector(m.nodeSelector(dc))
	return targets
}

func (m *mcfg) setOwner(object client.Object, dc *sambanovav1alpha1.DeviceConfig) error {
	if object.GetResourceVersion() != "" && !m.OwnedBy(object, dc) {
		return fmt.Errorf("%T %q belongs to another owner", object, object.GetName())
	}
	annotations := object.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[OwnerNameAnnotation] = dc.Name
	annotations[OwnerNamespaceAnnotation] = dc.Namespace
	object.SetAnnotations(annotations)
	return nil
}

func (m *mcfg) OwnedBy(object client.Object, dc *sambanovav1alpha1.DeviceConfig) bool {
	key, ok := m.OwnerKey(object)
	return ok && key == client.ObjectKeyFromObject(dc)
}

func (m *mcfg) OwnerKey(object client.Object) (client.ObjectKey, bool) {
	annotations := object.GetAnnotations()
	key := client.ObjectKey{
		Name:      annotations[OwnerNameAnnotation],
		Namespace: annotations[OwnerNamespaceAnnotation],
	}
	if key.Name == "" || key.Namespace == "" {
		return client.ObjectKey{}, false
	}
	return key, true
}

// ExpectedRender returns the render named in the pool's desired configuration.
func (m *mcfg) ExpectedRender(pool *mcfgv1.MachineConfigPool) string {
	return pool.Spec.Configuration.Name
}
