package daemonset

import (
	"maps"

	kmmlabels "github.com/rh-ecosystem-edge/kernel-module-management/pkg/labels"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/constants"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	sndServiceAccount  = "sambanova-gpu-operator-snd"
	sndPortName        = "snml"
	kshimVolumeName    = "kshim-intfc"
	kshimHostPath      = "/var/opt/sambaflow/runtime/kshim_intfc/lib"
	kshimRuntimePath   = "/opt/sambaflow/runtime/kshim_intfc/lib"
	kshimInitMountPath = "/host-kshim-intfc"

	devicePluginServiceAccount     = "sambanova-gpu-operator-kmm-device-plugin"
	kubeletDevicePluginsVolumeName = "kubelet-device-plugins"
	kubeletDevicePluginsPath       = "/var/lib/kubelet/device-plugins"
)

//go:generate mockgen -source=daemonset.go -package=daemonset -destination=mock_daemonset.go DaemonSetAPI
type DaemonSetAPI interface {
	SetSNDDaemonSetAsDesired(ds *appsv1.DaemonSet, devConfig *sambanovav1alpha1.DeviceConfig) error
	SetDevicePluginDaemonSetAsDesired(ds *appsv1.DaemonSet, devConfig *sambanovav1alpha1.DeviceConfig) error
}

type daemonSet struct {
	scheme *runtime.Scheme
}

func NewDaemonSet(scheme *runtime.Scheme) DaemonSetAPI {
	return &daemonSet{scheme: scheme}
}

// SNDPodLabels identifies the pods for a DeviceConfig's SND DaemonSet.
func SNDPodLabels(deviceConfigName string) map[string]string {
	return map[string]string{
		constants.AppNameLabel:     constants.SNDAppName,
		constants.AppInstanceLabel: deviceConfigName,
	}
}

func (d *daemonSet) SetSNDDaemonSetAsDesired(ds *appsv1.DaemonSet, devConfig *sambanovav1alpha1.DeviceConfig) error {
	labels := SNDPodLabels(devConfig.Name)
	ds.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
	ds.Spec.Template.Labels = labels
	pod := &ds.Spec.Template.Spec
	pod.NodeSelector = map[string]string{
		kmmlabels.GetKernelModuleReadyNodeLabel(devConfig.Namespace, devConfig.Name): "",
	}
	// SND binds to loopback; host-networked clients on this node share it.
	pod.HostNetwork = true
	pod.DNSPolicy = corev1.DNSClusterFirstWithHostNet
	pod.ServiceAccountName = sndServiceAccount
	pod.InitContainers = []corev1.Container{{
		Name:                     "install-kshim",
		Image:                    utils.WithTagSuffix(devConfig.Spec.KshimImage, devConfig.Spec.ReleaseVersion),
		ImagePullPolicy:          corev1.PullAlways,
		TerminationMessagePath:   corev1.TerminationMessagePathDefault,
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		SecurityContext:          &corev1.SecurityContext{Privileged: ptr.To(true), RunAsUser: ptr.To[int64](0)},
		Command:                  []string{"/bin/cp"},
		Args:                     []string{kshimRuntimePath + "/libkshim_core.so", kshimInitMountPath + "/"},
		VolumeMounts:             []corev1.VolumeMount{{Name: kshimVolumeName, MountPath: kshimInitMountPath}},
	}}
	hugePagesResource := corev1.ResourceName(corev1.ResourceHugePagesPrefix + "1Gi")
	hugePages := resource.MustParse("1Gi")
	pod.Containers = []corev1.Container{
		{
			Name:                     "snd",
			Image:                    utils.WithTagSuffix(devConfig.Spec.SNDImage, devConfig.Spec.ReleaseVersion),
			ImagePullPolicy:          corev1.PullAlways,
			TerminationMessagePath:   corev1.TerminationMessagePathDefault,
			TerminationMessagePolicy: corev1.TerminationMessageReadFile,
			SecurityContext:          &corev1.SecurityContext{Privileged: ptr.To(true)},
			Env:                      []corev1.EnvVar{{Name: "LD_LIBRARY_PATH", Value: kshimRuntimePath}},
			VolumeMounts:             []corev1.VolumeMount{{Name: kshimVolumeName, MountPath: kshimRuntimePath}},
			Ports:                    []corev1.ContainerPort{{Name: sndPortName, ContainerPort: 50053, HostPort: 50053, Protocol: corev1.ProtocolTCP}},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					TCPSocket: &corev1.TCPSocketAction{
						Host: "127.0.0.1",
						Port: intstr.FromString(sndPortName),
					},
				},
				PeriodSeconds:    5,
				TimeoutSeconds:   1,
				FailureThreshold: 3,
			},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU: resource.MustParse("10m"),
					hugePagesResource:  hugePages,
				},
				Limits: corev1.ResourceList{
					hugePagesResource: hugePages,
				},
			},
		},
	}
	pod.Volumes = []corev1.Volume{{
		Name: kshimVolumeName,
		VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{
			Path: kshimHostPath, Type: ptr.To(corev1.HostPathDirectoryOrCreate),
		}},
	}}
	pod.ImagePullSecrets = nil
	if devConfig.Spec.ImageRepoSecret != nil {
		pod.ImagePullSecrets = []corev1.LocalObjectReference{*devConfig.Spec.ImageRepoSecret}
	}
	return controllerutil.SetControllerReference(devConfig, ds, d.scheme)
}

// DevicePluginPodLabels identifies the pods for a DeviceConfig's device plugin DaemonSet.
func DevicePluginPodLabels(deviceConfigName string) map[string]string {
	return map[string]string{
		constants.AppNameLabel:     constants.DevicePluginAppName,
		constants.AppInstanceLabel: deviceConfigName,
	}
}

func (d *daemonSet) SetDevicePluginDaemonSetAsDesired(ds *appsv1.DaemonSet, devConfig *sambanovav1alpha1.DeviceConfig) error {
	selectorLabels := DevicePluginPodLabels(devConfig.Name)
	podLabels := maps.Clone(selectorLabels)
	podLabels["app.kubernetes.io/component"] = constants.DevicePluginComponent
	podLabels["app.kubernetes.io/part-of"] = "sambanova-gpu-operator"
	if ds.Labels == nil {
		ds.Labels = make(map[string]string, len(podLabels))
	}
	maps.Copy(ds.Labels, podLabels)
	ds.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorLabels}
	ds.Spec.Template.Labels = podLabels

	pod := &ds.Spec.Template.Spec
	pod.NodeSelector = map[string]string{
		kmmlabels.GetKernelModuleReadyNodeLabel(devConfig.Namespace, devConfig.Name):         "",
		utils.PodReadyNodeLabel(devConfig.Namespace, devConfig.Name, constants.SNDComponent): "",
	}
	// SND listens on the node's loopback at 127.0.0.1:50053.
	pod.HostNetwork = true
	pod.DNSPolicy = corev1.DNSClusterFirstWithHostNet
	pod.PriorityClassName = "system-node-critical"
	pod.ServiceAccountName = devicePluginServiceAccount
	pod.Containers = []corev1.Container{{
		Name:                     "device-plugin",
		Image:                    utils.WithTagSuffix(devConfig.Spec.DevicePluginImage, devConfig.Spec.ReleaseVersion),
		ImagePullPolicy:          corev1.PullAlways,
		TerminationMessagePath:   corev1.TerminationMessagePathDefault,
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		SecurityContext:          &corev1.SecurityContext{Privileged: ptr.To(true)},
		VolumeMounts: []corev1.VolumeMount{
			{Name: kubeletDevicePluginsVolumeName, MountPath: kubeletDevicePluginsPath},
			{Name: "sys", MountPath: "/sys"},
		},
	}}
	pod.Volumes = []corev1.Volume{
		{
			Name: kubeletDevicePluginsVolumeName,
			VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{
				Path: kubeletDevicePluginsPath, Type: ptr.To(corev1.HostPathDirectory),
			}},
		},
		{
			Name: "sys",
			VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{
				Path: "/sys", Type: ptr.To(corev1.HostPathDirectory),
			}},
		},
	}
	pod.Tolerations = []corev1.Toleration{
		{Key: constants.UpgradeTaintTolerationKey, Operator: corev1.TolerationOpEqual, Value: "true", Effect: corev1.TaintEffectNoExecute},
		{Key: corev1.TaintNodeDiskPressure, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
		{Key: corev1.TaintNodeMemoryPressure, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
		{Key: corev1.TaintNodePIDPressure, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
	}
	pod.ImagePullSecrets = nil
	if devConfig.Spec.ImageRepoSecret != nil {
		pod.ImagePullSecrets = []corev1.LocalObjectReference{*devConfig.Spec.ImageRepoSecret}
	}
	return controllerutil.SetControllerReference(devConfig, ds, d.scheme)
}
