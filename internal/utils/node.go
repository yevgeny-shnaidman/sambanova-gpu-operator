package utils

import "k8s.io/apimachinery/pkg/types"

// MachineConfigReadyLabel is set to "true" when the node has applied the
// rendered MachineConfig for the DeviceConfig identified by uid.
func MachineConfigReadyLabel(uid types.UID) string {
	return "rdu.operator.sambanova.com/mc-ready-" + string(uid)
}
