package constants

const (
	AppNameLabel     = "app.kubernetes.io/name"
	AppInstanceLabel = "app.kubernetes.io/instance"

	SNDAppName          = "sambanova-snd"
	DevicePluginAppName = "sambanova-device-plugin"

	SNDComponent          = "snd"
	DevicePluginComponent = "device-plugin"

	UpgradeTaintTolerationKey = "sambanova-driver-upgrade"
	PodReadinessFinalizer     = "rdu.operator.sambanova.com/pod-readiness"
)
