package controllers

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	mockclient "github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/client"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/constants"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/filter"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	testSNDReadyLabel          = "rdu.operator.sambanova.com/accelerators.rdu.snd.ready"
	testDevicePluginReadyLabel = "rdu.operator.sambanova.com/accelerators.rdu.device-plugin.ready"
	testOtherPodFinalizer      = "example.com/other-controller"
)

var _ = Describe("Pod readiness events", func() {
	pod := readinessTestPod("sambanova-snd", corev1.ConditionFalse)
	ready := readinessTestPod("sambanova-snd", corev1.ConditionTrue)
	relabeled := ready.DeepCopy()
	relabeled.Labels["example.com/changed"] = "true"
	terminating := ready.DeepCopy()
	now := metav1.Now()
	terminating.DeletionTimestamp = &now

	DescribeTable("filters pod updates", func(old, new *corev1.Pod, reconcile bool) {
		Expect(filter.PodReadinessEvents().Update(event.UpdateEvent{ObjectOld: old, ObjectNew: new})).To(Equal(reconcile))
	},
		Entry("pod becomes ready", pod, ready, true),
		Entry("pod becomes unready", ready, pod, true),
		Entry("deletion timestamp is set while Ready remains true", ready, terminating, true),
		Entry("deletion timestamp is already set and Ready remains true", terminating, terminating, false),
		Entry("another label changes while the pod remains ready", ready, relabeled, false),
		Entry("unrelated pod becomes ready",
			readinessTestPod("unrelated", corev1.ConditionFalse), readinessTestPod("unrelated", corev1.ConditionTrue), false),
	)

	It("replays existing readiness or deletion state when discovering pods", func() {
		unscheduled := pod.DeepCopy()
		unscheduled.Spec.NodeName = ""
		newlyCreated := pod.DeepCopy()
		newlyCreated.Status.Conditions = nil
		unscheduledTerminating := unscheduled.DeepCopy()
		unscheduledTerminating.DeletionTimestamp = &now
		unscheduledTerminating.Status.Conditions = nil

		predicate := filter.PodReadinessEvents()
		Expect(predicate.Create(event.CreateEvent{Object: pod})).To(BeTrue())
		Expect(predicate.Create(event.CreateEvent{Object: ready})).To(BeTrue())
		Expect(predicate.Create(event.CreateEvent{Object: readinessTestPod("sambanova-device-plugin", corev1.ConditionUnknown)})).To(BeTrue())
		Expect(predicate.Create(event.CreateEvent{Object: unscheduledTerminating})).To(BeTrue())
		Expect(predicate.Create(event.CreateEvent{Object: newlyCreated})).To(BeFalse())
		Expect(predicate.Create(event.CreateEvent{Object: unscheduled})).To(BeFalse())
		Expect(predicate.Create(event.CreateEvent{Object: readinessTestPod("unrelated", corev1.ConditionTrue)})).To(BeFalse())
	})

	It("ignores delete and generic events", func() {
		predicate := filter.PodReadinessEvents()
		Expect(predicate.Delete(event.DeleteEvent{Object: terminating})).To(BeFalse())
		Expect(predicate.Generic(event.GenericEvent{Object: ready})).To(BeFalse())
	})
})

var _ = Describe("PodReadinessReconciler", func() {
	ctx := context.Background()
	var (
		kubeClient *mockclient.MockClient
		reconciler reconcile.Reconciler
		node       corev1.Node
	)

	BeforeEach(func() {
		mockController := gomock.NewController(GinkgoT())
		kubeClient = mockclient.NewMockClient(mockController)
		reconciler = reconcile.AsReconciler[*corev1.Pod](kubeClient, NewPodReadinessReconciler(kubeClient))
		node = corev1.Node{ObjectMeta: metav1.ObjectMeta{
			Name:            "node-a",
			ResourceVersion: "1",
			Labels:          map[string]string{"example.com/keep": "present"},
		}}
	})

	DescribeTable("updates the node's readiness label", func(appName, label string, status corev1.ConditionStatus) {
		pod := readinessTestPod(appName, status)
		key := client.ObjectKeyFromObject(pod)
		expectedNode := node.DeepCopy()
		if status == corev1.ConditionTrue {
			expectedNode.Labels[label] = ""
		} else {
			node.Labels[label] = ""
		}

		gomock.InOrder(
			kubeClient.EXPECT().Get(ctx, key, gomock.AssignableToTypeOf(&corev1.Pod{})).SetArg(2, *pod),
			kubeClient.EXPECT().Get(ctx, client.ObjectKeyFromObject(&node), gomock.AssignableToTypeOf(&corev1.Node{})).SetArg(2, node),
			kubeClient.EXPECT().Patch(ctx, expectedNode, gomock.Any()).Return(nil),
		)
		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	},
		Entry("adds the SND label for the DaemonSet spelling", "sambanova-snd", testSNDReadyLabel, corev1.ConditionTrue),
		Entry("adds the device plugin label", "sambanova-device-plugin", testDevicePluginReadyLabel, corev1.ConditionTrue),
		Entry("removes the device plugin label when readiness is unknown", "sambanova-device-plugin", testDevicePluginReadyLabel, corev1.ConditionUnknown),
	)

	Context("when a ready pod is terminating", func() {
		var pod *corev1.Pod
		var key client.ObjectKey

		BeforeEach(func() {
			pod = readinessTestPod("sambanova-snd", corev1.ConditionTrue)
			now := metav1.Now()
			pod.DeletionTimestamp = &now
			pod.Finalizers = []string{constants.PodReadinessFinalizer, testOtherPodFinalizer}
			key = client.ObjectKeyFromObject(pod)
			node.Labels[testSNDReadyLabel] = ""
			node.Labels[testDevicePluginReadyLabel] = ""
			kubeClient.EXPECT().Get(ctx, key, gomock.AssignableToTypeOf(&corev1.Pod{})).SetArg(2, *pod)
		})

		It("removes the node label before patching only the readiness finalizer", func() {
			expectedNode := node.DeepCopy()
			delete(expectedNode.Labels, testSNDReadyLabel)
			gomock.InOrder(
				kubeClient.EXPECT().Get(ctx, client.ObjectKeyFromObject(&node), gomock.AssignableToTypeOf(&corev1.Node{})).SetArg(2, node),
				kubeClient.EXPECT().Patch(ctx, expectedNode, gomock.Any()).Return(nil),
				kubeClient.EXPECT().Patch(ctx, gomock.AssignableToTypeOf(&corev1.Pod{}), gomock.Any()).DoAndReturn(
					func(_ context.Context, obj client.Object, patch client.Patch, _ ...client.PatchOption) error {
						data, err := patch.Data(obj)
						Expect(err).NotTo(HaveOccurred())
						Expect(data).To(MatchJSON(`{"metadata":{"resourceVersion":"1","finalizers":["example.com/other-controller"]}}`))
						return nil
					},
				),
			)
			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
		})

		It("keeps the finalizer if the node patch fails", func() {
			patchErr := errors.New("node patch failed")
			gomock.InOrder(
				kubeClient.EXPECT().Get(ctx, client.ObjectKeyFromObject(&node), gomock.AssignableToTypeOf(&corev1.Node{})).SetArg(2, node),
				kubeClient.EXPECT().Patch(ctx, gomock.AssignableToTypeOf(&corev1.Node{}), gomock.Any()).Return(patchErr),
			)
			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(errors.Is(err, patchErr)).To(BeTrue())
		})

		It("removes the finalizer when the node is already gone", func() {
			expectedPod := pod.DeepCopy()
			expectedPod.Finalizers = []string{testOtherPodFinalizer}
			gomock.InOrder(
				kubeClient.EXPECT().Get(ctx, client.ObjectKeyFromObject(&node), gomock.AssignableToTypeOf(&corev1.Node{})).
					Return(k8serrors.NewNotFound(schema.GroupResource{Resource: "nodes"}, node.Name)),
				kubeClient.EXPECT().Patch(ctx, expectedPod, gomock.Any()).Return(nil),
			)
			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
		})
	})
})

func readinessTestPod(appName string, status corev1.ConditionStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       "accelerators",
			Name:            "component-pod",
			ResourceVersion: "1",
			Labels: map[string]string{
				"app.kubernetes.io/name":     appName,
				"app.kubernetes.io/instance": "rdu",
			},
		},
		Spec: corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
			Type:   corev1.PodReady,
			Status: status,
		}}},
	}
}
