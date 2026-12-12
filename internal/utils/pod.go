package utils

import (
	"fmt"

	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/constants"
	corev1 "k8s.io/api/core/v1"
)

// PodReadinessComponent returns the component used in the node label for a supported pod.
func PodReadinessComponent(pod *corev1.Pod) string {
	switch pod.Labels[constants.AppNameLabel] {
	case constants.SNDAppName:
		return constants.SNDComponent
	case constants.DevicePluginAppName:
		return constants.DevicePluginComponent
	default:
		return ""
	}
}

// PodReadyNodeLabel returns the node label for a component of the DeviceConfig.
func PodReadyNodeLabel(namespace, deviceConfigName, component string) string {
	return fmt.Sprintf("rdu.operator.sambanova.com/%s.%s.%s.ready", namespace, deviceConfigName, component)
}

// IsPodReady reports whether the pod's Ready condition is True.
func IsPodReady(pod *corev1.Pod) bool {
	condition := PodReadyCondition(pod)
	return condition != nil && condition.Status == corev1.ConditionTrue
}

// PodReadyCondition returns the pod's Ready condition, if present.
func PodReadyCondition(pod *corev1.Pod) *corev1.PodCondition {
	for i := range pod.Status.Conditions {
		if pod.Status.Conditions[i].Type == corev1.PodReady {
			return &pod.Status.Conditions[i]
		}
	}
	return nil
}
