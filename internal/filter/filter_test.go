package filter

import (
	"testing"

	mcfgv1 "github.com/openshift/api/machineconfiguration/v1"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	mockclient "github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/client"
	mcfgmock "github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/mcfg/mock"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestMachineConfigNodeEvents(t *testing.T) {
	previousRender := machineConfigTestNode("rendered-old", "rendered-old", "Done")
	configuring := machineConfigTestNode("rendered-old", "rendered-new", "Working")
	configured := machineConfigTestNode("rendered-new", "rendered-new", "Done")
	relabeled := configured.DeepCopy()
	relabeled.Labels = map[string]string{"example.com/label": "changed"}

	for _, test := range []struct {
		name string
		old  *corev1.Node
		new  *corev1.Node
		want bool
	}{
		{name: "new render completes", old: configuring, new: configured, want: true},
		{name: "completion arrives in one update", old: previousRender, new: configured, want: true},
		{name: "daemon marks matching configs done", old: machineConfigTestNode("rendered-new", "rendered-new", "Working"), new: configured, want: true},
		{name: "desired config changes before rollout", old: previousRender, new: configuring},
		{name: "current config still differs", old: configuring, new: machineConfigTestNode("rendered-old", "rendered-new", "Done")},
		{name: "empty render", old: previousRender, new: machineConfigTestNode("", "", "Done")},
		{name: "label changes without a rollout", old: configured, new: relabeled},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := MachineConfigNodeEvents().Update(event.UpdateEvent{ObjectOld: test.old, ObjectNew: test.new})
			if got != test.want {
				t.Errorf("Update = %v, want %v", got, test.want)
			}
		})
	}

	predicate := MachineConfigNodeEvents()
	if predicate.Create(event.CreateEvent{Object: configured}) ||
		predicate.Delete(event.DeleteEvent{Object: configured}) ||
		predicate.Generic(event.GenericEvent{Object: configured}) {
		t.Error("expected only update events to be accepted")
	}
}

func TestMachineConfigOwnerRequests(t *testing.T) {
	machineConfig := mcfgmock.NewMockMCFG(gomock.NewController(t))
	filter := NewMachineConfigFilter(nil, machineConfig)
	key := client.ObjectKey{Namespace: "operator", Name: "devices"}
	pool := &mcfgv1.MachineConfigPool{ObjectMeta: metav1.ObjectMeta{Name: "sambanova-pool"}}
	unowned := &mcfgv1.MachineConfig{ObjectMeta: metav1.ObjectMeta{Name: "rendered-worker"}}
	machineConfig.EXPECT().OwnerKey(pool).Return(key, true)
	machineConfig.EXPECT().OwnerKey(unowned).Return(client.ObjectKey{}, false)

	if got := filter.MachineConfigOwnerRequests(t.Context(), pool); len(got) != 1 || got[0].NamespacedName != key {
		t.Errorf("requests for owned pool = %v, want [%v]", got, key)
	}
	if got := filter.MachineConfigOwnerRequests(t.Context(), unowned); len(got) != 0 {
		t.Errorf("requests for unowned MachineConfig = %v, want none", got)
	}
}

func TestMachineConfigNodeHandler(t *testing.T) {
	const (
		targetLabel = "example.com/device"
		render      = "rendered-sambanova-current"
		oldRender   = "rendered-sambanova-previous"
	)
	dc := &sambanovav1alpha1.DeviceConfig{
		ObjectMeta: metav1.ObjectMeta{Namespace: "operator", Name: "devices", UID: "test-uid"},
	}
	key := client.ObjectKeyFromObject(dc)
	pool := mcfgv1.MachineConfigPool{
		ObjectMeta: metav1.ObjectMeta{Name: "sambanova-test-uid"},
	}
	targets := labels.SelectorFromSet(labels.Set{targetLabel: "true"})

	for _, test := range []struct {
		name           string
		appliedRender  string
		labelValue     string
		expectedRender string
		wantRequests   int
	}{
		{name: "target applied the exact expected render", appliedRender: render, labelValue: "true", expectedRender: render, wantRequests: 1},
		{name: "pool has no desired render", appliedRender: render, labelValue: "true"},
		{name: "new snapshot reports the previous render", appliedRender: oldRender, labelValue: "true", expectedRender: render},
		{name: "node is outside the DeviceConfig targets", appliedRender: render, labelValue: "false", expectedRender: render},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			ctrl := gomock.NewController(t)
			kubeClient := mockclient.NewMockClient(ctrl)
			machineConfig := mcfgmock.NewMockMCFG(ctrl)
			filter := NewMachineConfigFilter(kubeClient, machineConfig)
			kubeClient.EXPECT().List(ctx, &mcfgv1.MachineConfigPoolList{}).
				SetArg(1, mcfgv1.MachineConfigPoolList{Items: []mcfgv1.MachineConfigPool{pool}})
			machineConfig.EXPECT().ExpectedRender(&pool).Return(test.expectedRender)
			if test.appliedRender == test.expectedRender {
				machineConfig.EXPECT().OwnerKey(&pool).Return(key, true)
				kubeClient.EXPECT().Get(ctx, key, &sambanovav1alpha1.DeviceConfig{}).SetArg(2, *dc)
				machineConfig.EXPECT().OwnedBy(&pool, dc).Return(true)
				machineConfig.EXPECT().PoolName(dc).Return(pool.Name)
				machineConfig.EXPECT().TargetSelector(dc).Return(targets)
			}

			oldNode := machineConfigTestNode(render, render, "Done")
			oldNode.Labels = map[string]string{targetLabel: "true"}
			node := machineConfigTestNode(test.appliedRender, test.appliedRender, "Done")
			node.Labels = map[string]string{targetLabel: test.labelValue}
			queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
			defer queue.ShutDown()
			filter.MachineConfigNodeHandler().Update(ctx, event.UpdateEvent{ObjectOld: oldNode, ObjectNew: node}, queue)
			if got := queue.Len(); got != test.wantRequests {
				t.Fatalf("queue length = %d, want %d", got, test.wantRequests)
			}
			if test.wantRequests != 0 {
				request, _ := queue.Get()
				queue.Done(request)
				if request.NamespacedName != key {
					t.Errorf("queued DeviceConfig = %v, want %v", request.NamespacedName, key)
				}
			}
		})
	}
}

func machineConfigTestNode(current, desired, state string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Annotations: map[string]string{
			"machineconfiguration.openshift.io/currentConfig": current,
			"machineconfiguration.openshift.io/desiredConfig": desired,
			"machineconfiguration.openshift.io/state":         state,
		},
	}}
}
