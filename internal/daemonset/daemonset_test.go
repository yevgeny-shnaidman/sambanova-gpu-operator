package daemonset

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
)

var _ = Describe("SetSNDDaemonSetAsDesired", func() {
	var (
		config  *sambanovav1alpha1.DeviceConfig
		ds      *appsv1.DaemonSet
		handler DaemonSetAPI
	)

	BeforeEach(func() {
		scheme := runtime.NewScheme()
		Expect(sambanovav1alpha1.AddToScheme(scheme)).To(Succeed())
		config = &sambanovav1alpha1.DeviceConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "accelerators", Namespace: "operator", UID: types.UID("config-uid")},
			Spec: sambanovav1alpha1.DeviceConfigSpec{
				ReleaseVersion: "2.0",
				SNDImage:       "registry.example.com/snd:abi",
				KshimImage:     "registry.example.com:5000/kshim",
			},
		}
		ds = &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "snd-accelerators", Namespace: config.Namespace}}
		handler = NewDaemonSet(scheme)
	})

	It("uses the release-tagged images and the SND image's default entrypoint", func() {
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		pod := ds.Spec.Template.Spec
		Expect(pod.InitContainers).To(HaveLen(1))
		Expect(pod.InitContainers[0].Image).To(Equal("registry.example.com:5000/kshim:2.0"))
		Expect(pod.Containers).To(HaveLen(1))
		snd := pod.Containers[0]
		Expect(snd.Image).To(Equal("registry.example.com/snd:abi-2.0"))
		Expect(snd.Command).To(BeEmpty())
		Expect(snd.Args).To(BeEmpty())
	})

	DescribeTable("selects nodes with the corresponding KMM ready label", func(nodeLabels labels.Set, matches bool) {
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		selector := labels.SelectorFromSet(ds.Spec.Template.Spec.NodeSelector)
		Expect(selector.Matches(nodeLabels)).To(Equal(matches))
	},
		Entry("matching module and namespace", labels.Set{"kmm.node.kubernetes.io/operator.accelerators.ready": ""}, true),
		Entry("different namespace", labels.Set{"kmm.node.kubernetes.io/other.accelerators.ready": ""}, false),
		Entry("different module", labels.Set{"kmm.node.kubernetes.io/operator.other.ready": ""}, false),
		Entry("missing ready label", labels.Set{}, false),
	)

	It("sets the controller reference and a selector matching its pods", func() {
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		Expect(metav1.IsControlledBy(ds, config)).To(BeTrue())
		selector, err := metav1.LabelSelectorAsSelector(ds.Spec.Selector)
		Expect(err).NotTo(HaveOccurred())
		Expect(selector.Matches(labels.Set(ds.Spec.Template.Labels))).To(BeTrue())
	})

	It("installs the KShim library on the node before starting SND with that directory", func() {
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		pod := ds.Spec.Template.Spec
		Expect(pod.InitContainers).To(HaveLen(1))
		Expect(pod.Containers).To(HaveLen(1))
		Expect(pod.Volumes).To(HaveLen(1))

		volume := pod.Volumes[0]
		Expect(volume.HostPath).NotTo(BeNil())
		Expect(volume.HostPath.Path).To(Equal("/var/opt/sambaflow/runtime/kshim_intfc/lib"))
		Expect(volume.HostPath.Type).To(HaveValue(Equal(corev1.HostPathDirectoryOrCreate)))

		init := pod.InitContainers[0]
		Expect(init.Command).To(Equal([]string{"/bin/cp"}))
		Expect(init.Args).To(Equal([]string{"/opt/sambaflow/runtime/kshim_intfc/lib/libkshim_core.so", "/host-kshim-intfc/"}))
		Expect(init.VolumeMounts).To(Equal([]corev1.VolumeMount{{Name: volume.Name, MountPath: "/host-kshim-intfc"}}))
		Expect(init.SecurityContext.Privileged).To(HaveValue(BeTrue()))
		Expect(init.SecurityContext.RunAsUser).To(HaveValue(BeZero()))

		snd := pod.Containers[0]
		Expect(snd.SecurityContext.Privileged).To(HaveValue(BeTrue()))
		Expect(snd.Env).To(ContainElement(corev1.EnvVar{Name: "LD_LIBRARY_PATH", Value: "/opt/sambaflow/runtime/kshim_intfc/lib"}))
		Expect(snd.VolumeMounts).To(Equal([]corev1.VolumeMount{{Name: volume.Name, MountPath: "/opt/sambaflow/runtime/kshim_intfc/lib"}}))
	})

	It("shares the host network and probes the SNML loopback port", func() {
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		pod := ds.Spec.Template.Spec
		Expect(pod.HostNetwork).To(BeTrue())
		Expect(pod.DNSPolicy).To(Equal(corev1.DNSClusterFirstWithHostNet))
		Expect(pod.Containers).To(HaveLen(1))
		snd := pod.Containers[0]
		Expect(snd.Ports).To(ContainElement(corev1.ContainerPort{Name: "snml", ContainerPort: 50053, HostPort: 50053, Protocol: corev1.ProtocolTCP}))
		Expect(snd.ReadinessProbe).NotTo(BeNil())
		Expect(snd.ReadinessProbe.TCPSocket).To(Equal(&corev1.TCPSocketAction{
			Host: "127.0.0.1",
			Port: intstr.FromString("snml"),
		}))
	})

	It("uses the dedicated SND service account", func() {
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		Expect(ds.Spec.Template.Spec.ServiceAccountName).To(Equal("sambanova-gpu-operator-snd"))
	})

	It("reserves one 1 GiB huge page for SND", func() {
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		pod := ds.Spec.Template.Spec
		Expect(pod.Containers).To(HaveLen(1))
		Expect(pod.InitContainers).To(HaveLen(1))

		hugePages := corev1.ResourceName("hugepages-1Gi")
		snd := pod.Containers[0].Resources
		Expect(snd.Requests).To(HaveKeyWithValue(hugePages, resource.MustParse("1Gi")))
		Expect(snd.Limits).To(HaveKeyWithValue(hugePages, resource.MustParse("1Gi")))
		Expect(snd.Requests).To(HaveKeyWithValue(corev1.ResourceCPU, resource.MustParse("10m")))

		init := pod.InitContainers[0].Resources
		Expect(init.Requests).NotTo(HaveKey(hugePages))
		Expect(init.Limits).NotTo(HaveKey(hugePages))
	})

	It("adds and removes the configured image pull secret", func() {
		config.Spec.ImageRepoSecret = &corev1.LocalObjectReference{Name: "pull-secret"}
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		Expect(ds.Spec.Template.Spec.ImagePullSecrets).To(Equal([]corev1.LocalObjectReference{{Name: "pull-secret"}}))

		config.Spec.ImageRepoSecret = nil
		Expect(handler.SetSNDDaemonSetAsDesired(ds, config)).To(Succeed())
		Expect(ds.Spec.Template.Spec.ImagePullSecrets).To(BeEmpty())
	})
})

var _ = Describe("SetDevicePluginDaemonSetAsDesired", func() {
	var (
		config  *sambanovav1alpha1.DeviceConfig
		ds      *appsv1.DaemonSet
		handler DaemonSetAPI
	)

	BeforeEach(func() {
		scheme := runtime.NewScheme()
		Expect(sambanovav1alpha1.AddToScheme(scheme)).To(Succeed())
		config = &sambanovav1alpha1.DeviceConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "accelerators", Namespace: "operator", UID: types.UID("config-uid")},
			Spec: sambanovav1alpha1.DeviceConfigSpec{
				ReleaseVersion:    "2.0",
				SNDImage:          "registry.example.com/snd:v2",
				KshimImage:        "registry.example.com/kshim:v3",
				DevicePluginImage: "registry.example.com/sambanova-device-plugin:v2",
				DriverVersion:     "2.0",
				ImageRepoSecret:   &corev1.LocalObjectReference{Name: "pull-secret"},
			},
		}
		ds = &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "device-plugin-accelerators", Namespace: config.Namespace}}
		handler = NewDaemonSet(scheme)
		Expect(handler.SetDevicePluginDaemonSetAsDesired(ds, config)).To(Succeed())
	})

	It("selects its own pods and requires both the KMM Module and SND ready labels on nodes", func() {
		Expect(metav1.IsControlledBy(ds, config)).To(BeTrue())
		Expect(ds.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{
			"kmm.node.kubernetes.io/operator.accelerators.ready":         "",
			"rdu.operator.sambanova.com/operator.accelerators.snd.ready": "",
		}))
		selector, err := metav1.LabelSelectorAsSelector(ds.Spec.Selector)
		Expect(err).NotTo(HaveOccurred())
		Expect(selector.Matches(labels.Set(ds.Spec.Template.Labels))).To(BeTrue())

		snd := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "snd-accelerators", Namespace: config.Namespace}}
		Expect(handler.SetSNDDaemonSetAsDesired(snd, config)).To(Succeed())
		Expect(selector.Matches(labels.Set(snd.Spec.Template.Labels))).To(BeFalse())
	})

	It("runs the configured device plugin with access to the kubelet registration socket and sysfs", func() {
		pod := ds.Spec.Template.Spec
		Expect(pod.Containers).To(HaveLen(1))
		plugin := pod.Containers[0]
		Expect(plugin.Name).To(Equal("device-plugin"))
		Expect(plugin.Image).To(Equal("registry.example.com/sambanova-device-plugin:v2-2.0"))
		Expect(plugin.Command).To(BeEmpty())
		Expect(plugin.Args).To(BeEmpty())
		Expect(plugin.SecurityContext).NotTo(BeNil())
		Expect(plugin.SecurityContext.Privileged).To(HaveValue(BeTrue()))
		Expect(plugin.VolumeMounts).To(Equal([]corev1.VolumeMount{
			{Name: "kubelet-device-plugins", MountPath: "/var/lib/kubelet/device-plugins"},
			{Name: "sys", MountPath: "/sys"},
		}))
		Expect(pod.Volumes).To(ConsistOf(
			corev1.Volume{
				Name: "kubelet-device-plugins",
				VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{
					Path: "/var/lib/kubelet/device-plugins", Type: ptr.To(corev1.HostPathDirectory),
				}},
			},
			corev1.Volume{
				Name: "sys",
				VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{
					Path: "/sys", Type: ptr.To(corev1.HostPathDirectory),
				}},
			},
		))
	})

	It("shares SND's host loopback and leaves TCP port 50053 available for SND", func() {
		pod := ds.Spec.Template.Spec
		Expect(pod.HostNetwork).To(BeTrue())
		Expect(pod.DNSPolicy).To(Equal(corev1.DNSClusterFirstWithHostNet))
		Expect(pod.Containers).To(HaveLen(1))
		Expect(pod.Containers[0].Ports).To(BeEmpty())
	})

	It("runs as a node critical workload with the device plugin service account and tolerations", func() {
		pod := ds.Spec.Template.Spec
		Expect(pod.PriorityClassName).To(Equal("system-node-critical"))
		Expect(pod.ServiceAccountName).To(Equal("sambanova-gpu-operator-kmm-device-plugin"))
		Expect(pod.Tolerations).To(ConsistOf(
			corev1.Toleration{Key: "sambanova-driver-upgrade", Operator: corev1.TolerationOpEqual, Value: "true", Effect: corev1.TaintEffectNoExecute},
			corev1.Toleration{Key: corev1.TaintNodeDiskPressure, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
			corev1.Toleration{Key: corev1.TaintNodeMemoryPressure, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
			corev1.Toleration{Key: corev1.TaintNodePIDPressure, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
		))
	})

	It("adds and removes the configured image pull secret", func() {
		Expect(ds.Spec.Template.Spec.ImagePullSecrets).To(Equal([]corev1.LocalObjectReference{{Name: "pull-secret"}}))

		config.Spec.ImageRepoSecret = nil
		Expect(handler.SetDevicePluginDaemonSetAsDesired(ds, config)).To(Succeed())
		Expect(ds.Spec.Template.Spec.ImagePullSecrets).To(BeEmpty())
	})
})
