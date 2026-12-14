package mcfg

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	mcfgv1 "github.com/openshift/api/machineconfiguration/v1"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestMachineConfigMutatorsUseDeviceConfigOwner(t *testing.T) {
	config := New()
	dc := &sambanovav1alpha1.DeviceConfig{ObjectMeta: metav1.ObjectMeta{
		Name: "devices", Namespace: "operator", UID: "device-config-uid",
	}}
	mc := &mcfgv1.MachineConfig{}
	pool := &mcfgv1.MachineConfigPool{}
	for _, test := range []struct {
		name   string
		object client.Object
		mutate func() error
	}{
		{name: "MachineConfig", object: mc, mutate: func() error { return config.SetMachineConfigAsDesired(mc, dc) }},
		{name: "MachineConfigPool", object: pool, mutate: func() error { return config.SetMachineConfigPoolAsDesired(pool, dc) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			want := map[string]string{OwnerNameAnnotation: dc.Name, OwnerNamespaceAnnotation: dc.Namespace}
			if err := test.mutate(); err != nil {
				t.Fatal(err)
			}
			if got := test.object.GetAnnotations(); !maps.Equal(got, want) {
				t.Fatalf("new owner annotations = %v, want %v", got, want)
			}
			if key, ok := config.OwnerKey(test.object); !ok || key != client.ObjectKeyFromObject(dc) {
				t.Fatalf("owner key = %v, found = %v", key, ok)
			}
			test.object.SetResourceVersion("1")
			annotations := test.object.GetAnnotations()
			annotations["example.com/keep"] = "value"
			test.object.SetAnnotations(annotations)
			if err := test.mutate(); err != nil {
				t.Fatal(err)
			}
			want["example.com/keep"] = "value"
			if got := test.object.GetAnnotations(); !maps.Equal(got, want) {
				t.Errorf("updated annotations = %v, want %v", got, want)
			}
		})
	}
}

func TestSetMachineConfigAsDesired(t *testing.T) {
	config := New()
	dc := &sambanovav1alpha1.DeviceConfig{ObjectMeta: metav1.ObjectMeta{UID: "device-config-uid"}}
	mc := &mcfgv1.MachineConfig{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"example.com/keep": "value", mcfgv1.MachineConfigRoleLabelKey: "old-role"}},
		Spec:       mcfgv1.MachineConfigSpec{KernelArguments: []string{"old-argument"}, FIPS: true},
	}
	if err := config.SetMachineConfigAsDesired(mc, dc); err != nil {
		t.Fatal(err)
	}
	wantLabels := map[string]string{"example.com/keep": "value", mcfgv1.MachineConfigRoleLabelKey: config.PoolName(dc)}
	if !maps.Equal(mc.Labels, wantLabels) {
		t.Errorf("MachineConfig labels = %v, want %v", mc.Labels, wantLabels)
	}
	wantArgs := []string{"default_hugepagesz=1G", "hugepagesz=1G", "hugepages=0:2"}
	if !slices.Equal(mc.Spec.KernelArguments, wantArgs) {
		t.Errorf("MachineConfig kernel arguments = %v, want %v", mc.Spec.KernelArguments, wantArgs)
	}
	if !mc.Spec.FIPS {
		t.Error("MachineConfig lost existing FIPS setting")
	}
}

func TestSetMachineConfigPoolAsDesiredPreservesMCOConfiguration(t *testing.T) {
	config := New()
	dc := &sambanovav1alpha1.DeviceConfig{
		ObjectMeta: metav1.ObjectMeta{UID: "device-config-uid"},
		Spec:       sambanovav1alpha1.DeviceConfigSpec{Selector: map[string]string{"example.com/device": "true"}},
	}
	desired := mcfgv1.MachineConfigPoolStatusConfiguration{
		ObjectReference: corev1.ObjectReference{Name: "rendered-desired"},
		Source:          []corev1.ObjectReference{{Name: "00-worker"}},
	}
	status := mcfgv1.MachineConfigPoolStatus{
		Configuration: mcfgv1.MachineConfigPoolStatusConfiguration{ObjectReference: corev1.ObjectReference{Name: "rendered-applied"}},
		MachineCount:  2,
	}
	pool := &mcfgv1.MachineConfigPool{
		Spec:   mcfgv1.MachineConfigPoolSpec{Configuration: desired, Paused: true},
		Status: status,
	}
	if err := config.SetMachineConfigPoolAsDesired(pool, dc); err != nil {
		t.Fatal(err)
	}
	wantMachineConfigSelector := &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
		Key: mcfgv1.MachineConfigRoleLabelKey, Operator: metav1.LabelSelectorOpIn, Values: []string{"worker", config.PoolName(dc)},
	}}}
	if !reflect.DeepEqual(pool.Spec.MachineConfigSelector, wantMachineConfigSelector) {
		t.Errorf("pool MachineConfig selector = %v, want %v", pool.Spec.MachineConfigSelector, wantMachineConfigSelector)
	}
	wantNodeSelector := &metav1.LabelSelector{
		MatchLabels: map[string]string{"example.com/device": "true"},
		MatchExpressions: []metav1.LabelSelectorRequirement{
			{Key: "node-role.kubernetes.io/worker", Operator: metav1.LabelSelectorOpExists},
			{Key: "node-role.kubernetes.io/master", Operator: metav1.LabelSelectorOpDoesNotExist},
			{Key: "node-role.kubernetes.io/control-plane", Operator: metav1.LabelSelectorOpDoesNotExist},
		},
	}
	if !reflect.DeepEqual(pool.Spec.NodeSelector, wantNodeSelector) {
		t.Errorf("pool Node selector = %v, want %v", pool.Spec.NodeSelector, wantNodeSelector)
	}
	if !pool.Spec.Paused || !reflect.DeepEqual(pool.Spec.Configuration, desired) || !reflect.DeepEqual(pool.Status, status) {
		t.Errorf("pool paused = %t, configuration = %+v, status = %+v", pool.Spec.Paused, pool.Spec.Configuration, pool.Status)
	}
}

func TestExpectedRender(t *testing.T) {
	config := New()
	for _, test := range []struct {
		name    string
		desired string
		applied string
	}{
		{name: "desired render without sources", desired: "rendered-sambanova"},
		{name: "desired render with an older applied render", desired: "rendered-sambanova", applied: "rendered-previous"},
		{name: "blank desired render with a populated status", applied: "rendered-previous"},
	} {
		t.Run(test.name, func(t *testing.T) {
			pool := &mcfgv1.MachineConfigPool{}
			pool.Spec.Configuration.Name = test.desired
			pool.Status.Configuration.Name = test.applied
			if got := config.ExpectedRender(pool); got != test.desired {
				t.Errorf("ExpectedRender() = %q, want %q", got, test.desired)
			}
		})
	}
}

func TestTargetSelectorMatchesTargetWorkers(t *testing.T) {
	const gpuLabel = "feature.node.kubernetes.io/sambanova-gpu"
	dc := &sambanovav1alpha1.DeviceConfig{
		Spec: sambanovav1alpha1.DeviceConfigSpec{Selector: map[string]string{gpuLabel: "true"}},
	}
	selector := New().TargetSelector(dc)
	for _, test := range []struct {
		name string
		node labels.Set
		want bool
	}{
		{name: "target worker", node: labels.Set{gpuLabel: "true", workerRoleLabel: ""}, want: true},
		{name: "other worker", node: labels.Set{workerRoleLabel: ""}},
		{name: "non-worker", node: labels.Set{gpuLabel: "true"}},
		{name: "control plane worker", node: labels.Set{gpuLabel: "true", workerRoleLabel: "", controlPlaneRoleLabel: ""}},
		{name: "master worker", node: labels.Set{gpuLabel: "true", workerRoleLabel: "", masterRoleLabel: ""}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := selector.Matches(test.node); got != test.want {
				t.Errorf("selector matches %v = %t, want %t", test.node, got, test.want)
			}
		})
	}
}
