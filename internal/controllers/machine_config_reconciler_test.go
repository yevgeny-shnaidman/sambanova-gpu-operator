package controllers

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"

	mcfgv1 "github.com/openshift/api/machineconfiguration/v1"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/mcfg"
	mcfgmock "github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/mcfg/mock"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/utils"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	testMachineConfigName     = "test-machine-config"
	testMachineConfigPoolName = "test-machine-pool"
)

func TestMachineConfigReconcilerLabelsNodesOnExpectedRender(t *testing.T) {
	const (
		feature = "feature.node.kubernetes.io/sambanova-gpu"
		render  = "rendered-sambanova-current"
		worker  = "node-role.kubernetes.io/worker"
	)
	args := []string{"default_hugepagesz=1G", "hugepagesz=1G", "hugepages=0:2"}
	dc := &sambanovav1alpha1.DeviceConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name: "devices", Namespace: "operator", UID: "test-uid", ResourceVersion: "1",
		},
		Spec: sambanovav1alpha1.DeviceConfigSpec{Selector: map[string]string{feature: "true"}},
	}
	completedNode := func(name, config, featureValue string) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: name, ResourceVersion: "1",
				Labels: map[string]string{worker: "", feature: featureValue},
				Annotations: map[string]string{
					"machineconfiguration.openshift.io/currentConfig": config,
					"machineconfiguration.openshift.io/desiredConfig": config,
					"machineconfiguration.openshift.io/state":         "Done",
				},
			},
			Status: corev1.NodeStatus{
				Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
				Allocatable: corev1.ResourceList{"hugepages-1Gi": resource.MustParse("2Gi")},
			},
		}
	}
	api := &machineConfigReconcileTestClient{
		deviceConfig: dc,
		configs:      make(map[string]*mcfgv1.MachineConfig),
		pools:        make(map[string]*mcfgv1.MachineConfigPool),
		nodes: map[string]*corev1.Node{
			"current":   completedNode("current", render, "true"),
			"previous":  completedNode("previous", "rendered-sambanova-previous", "true"),
			"unrelated": completedNode("unrelated", render, "false"),
		},
	}
	machineConfig := mcfgmock.NewMockMCFG(gomock.NewController(t))
	owner := gomock.Cond(func(got *sambanovav1alpha1.DeviceConfig) bool {
		return got != nil && got.UID == dc.UID && client.ObjectKeyFromObject(got) == client.ObjectKeyFromObject(dc)
	})
	nodeSelector := &metav1.LabelSelector{
		MatchLabels: map[string]string{feature: "true"},
		MatchExpressions: []metav1.LabelSelectorRequirement{{
			Key: worker, Operator: metav1.LabelSelectorOpExists,
		}},
	}
	targets, err := metav1.LabelSelectorAsSelector(nodeSelector)
	if err != nil {
		t.Fatal(err)
	}
	machineConfig.EXPECT().TargetSelector(owner).Return(targets).AnyTimes()
	machineConfig.EXPECT().Name(owner).Return(testMachineConfigName).AnyTimes()
	machineConfig.EXPECT().PoolName(owner).Return(testMachineConfigPoolName).AnyTimes()
	setOwner := func(object client.Object, config *sambanovav1alpha1.DeviceConfig) {
		object.SetAnnotations(map[string]string{
			mcfg.OwnerNameAnnotation:      config.Name,
			mcfg.OwnerNamespaceAnnotation: config.Namespace,
		})
	}
	machineConfig.EXPECT().SetMachineConfigAsDesired(gomock.Cond(func(mc *mcfgv1.MachineConfig) bool {
		return mc != nil && mc.Name == testMachineConfigName
	}), owner).DoAndReturn(func(mc *mcfgv1.MachineConfig, config *sambanovav1alpha1.DeviceConfig) error {
		setOwner(mc, config)
		mc.Labels = map[string]string{mcfgv1.MachineConfigRoleLabelKey: testMachineConfigPoolName}
		mc.Spec.KernelArguments = slices.Clone(args)
		return nil
	}).AnyTimes()
	machineConfigSelector := &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
		Key: mcfgv1.MachineConfigRoleLabelKey, Operator: metav1.LabelSelectorOpIn, Values: []string{"worker", testMachineConfigPoolName},
	}}}
	machineConfig.EXPECT().SetMachineConfigPoolAsDesired(gomock.Cond(func(pool *mcfgv1.MachineConfigPool) bool {
		return pool != nil && pool.Name == testMachineConfigPoolName
	}), owner).DoAndReturn(func(pool *mcfgv1.MachineConfigPool, config *sambanovav1alpha1.DeviceConfig) error {
		setOwner(pool, config)
		pool.Spec.NodeSelector = nodeSelector.DeepCopy()
		pool.Spec.MachineConfigSelector = machineConfigSelector.DeepCopy()
		return nil
	}).AnyTimes()
	expectRender := func(render string) {
		t.Helper()
		pool := gomock.Cond(func(pool *mcfgv1.MachineConfigPool) bool {
			return pool != nil && pool.Name == testMachineConfigPoolName && pool.Spec.Configuration.Name == render
		})
		machineConfig.EXPECT().ExpectedRender(pool).Return(render)
	}
	reconciler := NewMachineConfigReconciler(api, machineConfig)
	reconcile := func() {
		t.Helper()
		if _, err := reconciler.Reconcile(t.Context(), api.deviceConfig.DeepCopy()); err != nil {
			t.Fatal(err)
		}
	}
	assertLabels := func(readyNodes ...string) {
		t.Helper()
		for name, node := range api.nodes {
			value, hasLabel := node.Labels[utils.MachineConfigReadyLabel(dc.UID)]
			if expected := slices.Contains(readyNodes, name); hasLabel != expected || expected && value != "true" {
				t.Errorf("node %q eligibility label = %q, present = %t, want present = %t", name, value, hasLabel, expected)
			}
		}
	}
	expectRender("")
	reconcile()
	if !slices.Contains(api.deviceConfig.Finalizers, machineConfigFinalizer) {
		t.Fatal("expected MachineConfig finalizer to be persisted")
	}
	assertLabels()

	pool := api.pools[testMachineConfigPoolName]
	mc := api.configs[testMachineConfigName]
	if pool == nil || mc == nil {
		t.Fatalf("expected MachineConfigPool and MachineConfig, got pools %v and configs %v", api.pools, api.configs)
	}
	if role := mc.GetLabels()[mcfgv1.MachineConfigRoleLabelKey]; role != pool.GetName() {
		t.Errorf("MachineConfig role = %q, want %q", role, pool.GetName())
	}
	if !reflect.DeepEqual(pool.Spec.NodeSelector, nodeSelector) {
		t.Fatalf("MachineConfigPool node selector = %+v, want %+v", pool.Spec.NodeSelector, nodeSelector)
	}
	if !reflect.DeepEqual(pool.Spec.MachineConfigSelector, machineConfigSelector) {
		t.Fatalf("MachineConfigPool config selector = %+v, want %+v", pool.Spec.MachineConfigSelector, machineConfigSelector)
	}
	for _, object := range []client.Object{mc, pool} {
		annotations := object.GetAnnotations()
		got := client.ObjectKey{
			Namespace: annotations[mcfg.OwnerNamespaceAnnotation],
			Name:      annotations[mcfg.OwnerNameAnnotation],
		}
		if want := client.ObjectKeyFromObject(dc); got != want {
			t.Errorf("owner of %q = %v, want %v", object.GetName(), got, want)
		}
	}
	mc.Spec.KernelArguments = []string{"hugepages=0:1"}
	pool.Spec.NodeSelector.MatchLabels[feature] = "stale"
	configuration := testPoolConfiguration(render, mc.Name)
	pool.Spec.Configuration = configuration
	api.nodes["previous"].Labels[utils.MachineConfigReadyLabel(dc.UID)] = "true"
	expectRender(render)
	reconcile()
	assertLabels("current")
	if updatedArgs := api.configs[mc.Name].Spec.KernelArguments; !slices.Equal(updatedArgs, args) {
		t.Fatalf("MachineConfig arguments after patch = %v, want %v", updatedArgs, args)
	}

	pool = api.pools[pool.Name]
	if !reflect.DeepEqual(pool.Spec.NodeSelector, nodeSelector) {
		t.Fatalf("MachineConfigPool node selector after patch = %+v, want %+v", pool.Spec.NodeSelector, nodeSelector)
	}
	if got := pool.Spec.Configuration; got.Name != render || !slices.Equal(got.Source, configuration.Source) {
		t.Fatalf("MachineConfigPool configuration after patch = %+v, want %+v", got, configuration)
	}
	pool.Spec.Configuration = mcfgv1.MachineConfigPoolStatusConfiguration{}
	expectRender("")
	reconcile()
	assertLabels("current")

	pool.Spec.Configuration = configuration
	expectRender(render)
	reconcile()
	assertLabels("current")

	api.nodes["previous"] = completedNode("previous", render, "true")
	expectRender(render)
	reconcile()
	assertLabels("current", "previous")
}

func TestMachineConfigReconcilerRemovesOnlyItsFinalizer(t *testing.T) {
	now := metav1.Now()
	const otherFinalizer = "example.com/other-controller"
	dc := &sambanovav1alpha1.DeviceConfig{ObjectMeta: metav1.ObjectMeta{
		Name: "devices", Namespace: "operator", UID: "test-uid", ResourceVersion: "1",
		DeletionTimestamp: &now,
		Finalizers:        []string{deviceConfigFinalizer, machineConfigFinalizer, otherFinalizer},
	}}
	ownerAnnotations := map[string]string{
		mcfg.OwnerNameAnnotation:      dc.Name,
		mcfg.OwnerNamespaceAnnotation: dc.Namespace,
	}
	mc := &mcfgv1.MachineConfig{ObjectMeta: metav1.ObjectMeta{
		Name: testMachineConfigName, UID: "machine-config-uid", ResourceVersion: "1", Annotations: ownerAnnotations,
	}}
	pool := &mcfgv1.MachineConfigPool{ObjectMeta: metav1.ObjectMeta{
		Name: testMachineConfigPoolName, UID: "machine-config-pool-uid", ResourceVersion: "1", Annotations: ownerAnnotations,
	}}
	pool.Spec.Configuration = testPoolConfiguration("rendered-sambanova-with-kernel-args", mc.Name)
	pool.Status.Configuration = pool.Spec.Configuration
	readyKey := utils.MachineConfigReadyLabel(dc.UID)
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "worker", ResourceVersion: "1",
		Labels: map[string]string{readyKey: "true", "example.com/other-label": "value"},
	}}
	api := &machineConfigReconcileTestClient{
		deviceConfig: dc.DeepCopy(),
		configs:      map[string]*mcfgv1.MachineConfig{mc.Name: mc.DeepCopy()},
		pools:        map[string]*mcfgv1.MachineConfigPool{pool.Name: pool.DeepCopy()},
		nodes:        map[string]*corev1.Node{node.Name: node.DeepCopy()},
	}
	reconciler := NewMachineConfigReconciler(api, mcfgmock.NewMockMCFG(gomock.NewController(t)))
	for range 2 {
		if _, err := reconciler.Reconcile(t.Context(), api.deviceConfig.DeepCopy()); err != nil {
			t.Fatal(err)
		}
	}
	dc.Finalizers = []string{deviceConfigFinalizer, otherFinalizer}
	if !reflect.DeepEqual(api.deviceConfig, dc) {
		t.Errorf("DeviceConfig after deletion reconcile = %+v, want %+v", api.deviceConfig, dc)
	}
	if api.deviceConfigPatches != 1 || api.otherWrites != 0 {
		t.Errorf("deletion reconcile performed %d DeviceConfig patches and %d other writes, want one patch and zero other writes", api.deviceConfigPatches, api.otherWrites)
	}
	if !reflect.DeepEqual(api.configs[mc.Name], mc) || !reflect.DeepEqual(api.pools[pool.Name], pool) {
		t.Error("deletion reconcile changed the MachineConfig or MachineConfigPool")
	}
	if !reflect.DeepEqual(api.nodes[node.Name], node) {
		t.Error("deletion reconcile changed the node")
	}
}

func testPoolConfiguration(render, source string) mcfgv1.MachineConfigPoolStatusConfiguration {
	return mcfgv1.MachineConfigPoolStatusConfiguration{
		ObjectReference: corev1.ObjectReference{Name: render},
		Source: []corev1.ObjectReference{{
			Kind: "MachineConfig", APIVersion: mcfgv1.GroupVersion.String(), Name: source,
		}},
	}
}

type machineConfigReconcileTestClient struct {
	client.Client
	deviceConfig        *sambanovav1alpha1.DeviceConfig
	configs             map[string]*mcfgv1.MachineConfig
	pools               map[string]*mcfgv1.MachineConfigPool
	nodes               map[string]*corev1.Node
	deviceConfigPatches int
	otherWrites         int
}

func (c *machineConfigReconcileTestClient) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	switch out := obj.(type) {
	case *corev1.Node:
		if node := c.nodes[key.Name]; node != nil {
			node.DeepCopyInto(out)
			return nil
		}
	case *sambanovav1alpha1.DeviceConfig:
		if c.deviceConfig != nil && client.ObjectKeyFromObject(c.deviceConfig) == key {
			c.deviceConfig.DeepCopyInto(out)
			return nil
		}
	case *mcfgv1.MachineConfig:
		if config := c.configs[key.Name]; config != nil {
			config.DeepCopyInto(out)
			return nil
		}
	case *mcfgv1.MachineConfigPool:
		if pool := c.pools[key.Name]; pool != nil {
			pool.DeepCopyInto(out)
			return nil
		}
	default:
		return fmt.Errorf("unexpected Get for %T", obj)
	}
	return apierrors.NewNotFound(schema.GroupResource{Resource: obj.GetObjectKind().GroupVersionKind().Kind}, key.Name)
}

func (c *machineConfigReconcileTestClient) List(_ context.Context, list client.ObjectList, opts ...client.ListOption) error {
	selector := (&client.ListOptions{}).ApplyOptions(opts).LabelSelector
	matches := func(obj client.Object) bool {
		return selector == nil || selector.Matches(labels.Set(obj.GetLabels()))
	}
	switch out := list.(type) {
	case *corev1.NodeList:
		for _, node := range c.nodes {
			if matches(node) {
				out.Items = append(out.Items, *node.DeepCopy())
			}
		}
	case *mcfgv1.MachineConfigPoolList:
		for _, pool := range c.pools {
			if matches(pool) {
				out.Items = append(out.Items, *pool.DeepCopy())
			}
		}
	default:
		return fmt.Errorf("unexpected List for %T", list)
	}
	return nil
}

func (c *machineConfigReconcileTestClient) Create(_ context.Context, obj client.Object, _ ...client.CreateOption) error {
	c.otherWrites++
	if !slices.Contains(c.deviceConfig.Finalizers, machineConfigFinalizer) {
		return fmt.Errorf("create %T %q before persisting the MachineConfig finalizer", obj, obj.GetName())
	}
	switch object := obj.(type) {
	case *mcfgv1.MachineConfig:
		if c.configs[object.Name] != nil {
			return apierrors.NewAlreadyExists(mcfgv1.Resource("machineconfigs"), object.Name)
		}
		c.configs[object.Name] = object.DeepCopy()
	case *mcfgv1.MachineConfigPool:
		if c.configs[testMachineConfigName] == nil {
			return fmt.Errorf("create MachineConfigPool %q before its MachineConfig", object.Name)
		}
		if c.pools[object.Name] != nil {
			return apierrors.NewAlreadyExists(mcfgv1.Resource("machineconfigpools"), object.Name)
		}
		c.pools[object.Name] = object.DeepCopy()
	default:
		return fmt.Errorf("unexpected Create for %T %q", obj, obj.GetName())
	}
	return nil
}

func (c *machineConfigReconcileTestClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	c.otherWrites++
	stored := obj.DeepCopyObject().(client.Object)
	if err := c.Get(ctx, client.ObjectKeyFromObject(obj), stored); err != nil {
		return err
	}
	preconditions := (&client.DeleteOptions{}).ApplyOptions(opts).Preconditions
	if preconditions == nil || preconditions.UID == nil || *preconditions.UID != stored.GetUID() {
		return fmt.Errorf("Delete for %T %q requires the observed UID", obj, obj.GetName())
	}
	switch obj.(type) {
	case *mcfgv1.MachineConfig:
		delete(c.configs, obj.GetName())
	case *mcfgv1.MachineConfigPool:
		delete(c.pools, obj.GetName())
	default:
		return fmt.Errorf("unexpected Delete for %T %q", obj, obj.GetName())
	}
	return nil
}

func (c *machineConfigReconcileTestClient) Patch(_ context.Context, obj client.Object, patch client.Patch, _ ...client.PatchOption) error {
	if _, ok := obj.(*sambanovav1alpha1.DeviceConfig); ok {
		c.deviceConfigPatches++
	} else {
		c.otherWrites++
	}
	if _, err := patch.Data(obj); err != nil {
		return err
	}
	switch object := obj.(type) {
	case *corev1.Node:
		c.nodes[obj.GetName()] = object.DeepCopy()
	case *sambanovav1alpha1.DeviceConfig:
		c.deviceConfig = object.DeepCopy()
	case *mcfgv1.MachineConfig:
		c.configs[object.Name] = object.DeepCopy()
	case *mcfgv1.MachineConfigPool:
		c.pools[object.Name] = object.DeepCopy()
	default:
		return fmt.Errorf("unexpected Patch for %T", obj)
	}
	return nil
}
