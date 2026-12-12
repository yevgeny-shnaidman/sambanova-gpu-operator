package utils

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/constants"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = DescribeTable("PodReadinessComponent", func(labels map[string]string, expected string) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Labels: labels}}
	Expect(PodReadinessComponent(pod)).To(Equal(expected))
},
	Entry("identifies SND", map[string]string{constants.AppNameLabel: constants.SNDAppName}, "snd"),
	Entry("identifies the device plugin", map[string]string{constants.AppNameLabel: constants.DevicePluginAppName}, "device-plugin"),
	Entry("ignores an unrelated application", map[string]string{constants.AppNameLabel: "unrelated"}, ""),
	Entry("ignores a pod without the app name label", map[string]string{constants.AppInstanceLabel: "example"}, ""),
	Entry("ignores a pod without labels", nil, ""),
)

var _ = Describe("Pod readiness conditions", func() {
	containersReady := corev1.PodCondition{Type: corev1.ContainersReady, Status: corev1.ConditionTrue}
	ready := corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionTrue}
	unready := corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionFalse}
	unknown := corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionUnknown}

	DescribeTable("IsPodReady", func(conditions []corev1.PodCondition, expected bool) {
		pod := &corev1.Pod{Status: corev1.PodStatus{Conditions: conditions}}
		Expect(IsPodReady(pod)).To(Equal(expected))
	},
		Entry("looks past other conditions to find PodReady", []corev1.PodCondition{containersReady, ready}, true),
		Entry("treats a false Ready condition as unready", []corev1.PodCondition{containersReady, unready}, false),
		Entry("treats an unknown Ready condition as unready", []corev1.PodCondition{unknown}, false),
		Entry("treats a missing Ready condition as unready", []corev1.PodCondition{containersReady}, false),
		Entry("treats a pod without conditions as unready", nil, false),
	)

	It("finds an existing Ready condition regardless of its status", func() {
		pod := &corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{containersReady, unready}}}
		Expect(PodReadyCondition(pod)).To(Equal(&unready))
	})

	It("returns nil when only unrelated conditions exist", func() {
		pod := &corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{containersReady}}}
		Expect(PodReadyCondition(pod)).To(BeNil())
	})
})
