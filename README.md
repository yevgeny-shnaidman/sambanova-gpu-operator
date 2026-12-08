# sambanova-gpu-operator
// TODO(user): Add simple overview of use/purpose

## Description
// TODO(user): An in-depth paragraph about your project and overview of use

## Getting Started

### Prerequisites
- go version v1.26.0+
- docker version 17.03+.
- kubectl version v1.11.3+.
- Access to a Kubernetes v1.11.3+ cluster.
- Node Feature Discovery installed with a namespaced `NodeFeatureRule` CRD and PCI discovery enabled.

### To Deploy on the cluster
**Build and push your image to the location specified by `IMG`:**

```sh
make docker-build docker-push IMG=<some-registry>/sambanova-gpu-operator:tag
```

**NOTE:** This image ought to be published in the personal registry you specified.
And it is required to have access to pull the image from the working environment.
Make sure you have the proper permission to the registry if the above commands don’t work.

**Install the CRDs into the cluster:**

```sh
make install
```

**Deploy the Manager to the cluster with the image specified by `IMG`:**

```sh
make deploy IMG=<some-registry>/sambanova-gpu-operator:tag
```

Manager settings are read from `config/manager/controller_manager_config.yaml`.
Kustomize generates a ConfigMap from this file, mounts it at
`/controller_manager_config.yaml`, and passes that path to the operator through
`--config`. It configures health probes on `:8081`, metrics on
`127.0.0.1:8080`, and leader election. Metrics are available only inside the pod;
the default deployment does not expose a metrics Service. After editing the
configuration, run `make deploy` again. The ConfigMap name includes a content
hash, so configuration changes trigger a rollout.

> **NOTE**: If you encounter RBAC errors, you may need to grant yourself cluster-admin
privileges or be logged in as admin.

**Create instances of your solution**
You can apply the samples (examples) from the config/sample:

```sh
kubectl apply -n sambanova-gpu-operator -k config/samples/
```

>**NOTE**: Ensure that the samples has default values to test it out.

### To Uninstall
**Delete the instances (CRs) from the cluster:**

```sh
kubectl delete -n sambanova-gpu-operator -k config/samples/
```

**Delete the APIs(CRDs) from the cluster:**

```sh
make uninstall
```

**UnDeploy the controller from the cluster:**

```sh
make undeploy
```

## Node Feature Discovery

`make deploy` includes `config/nfd` through the default Kustomize overlay, creating
the `sambanova-gpu-operator-gpu-label-nfd-rule` NodeFeatureRule in the
`sambanova-gpu-operator` namespace. It sets
`feature.node.kubernetes.io/sambanova-gpu=true` on nodes with a PCI device whose
vendor is `1e0d` (SambaNova Systems) and device is `0005`. Both attributes must
match the same device. The rule
matches any hardware revision, including `f1`, because NFD's standard PCI
features do not expose the revision.

This deployment uses the namespaced NodeFeatureRule API installed in the target
cluster. `make undeploy` removes the rule as well as the operator deployment.

## DeviceConfig release version

Set `spec.releaseVersion` to a non-empty string shared by the driver, Kshim,
SND, and device plugin images. The operator appends it to the tag in
`spec.kshimImage`, `spec.sndImage`, and `spec.devicePluginImage`. With
`releaseVersion: "1.2.3"`, `registry.example.com/snd` becomes
`registry.example.com/snd:1.2.3`, and `registry.example.com/snd:ubi9` becomes
`registry.example.com/snd:ubi9-1.2.3`.

For the kernel module image, the operator also appends `-$KERNEL_VERSION`.
For example, `spec.driversImage: registry.example.com/driver:ubi9` produces
`registry.example.com/driver:ubi9-1.2.3-$KERNEL_VERSION`. KMM substitutes the
target node's kernel version. `spec.driverVersion` continues to select the driver
source for the KMM build.

## SND application

For each DeviceConfig, the operator reconciles an owned `snd-<deviceconfig-name>`
DaemonSet in the same namespace. SND runs only on nodes carrying the corresponding
KMM Module's `kmm.node.kubernetes.io/<namespace>.<deviceconfig-name>.ready` label.
KMM adds this label once the kernel module is ready and removes it when it is no
longer ready.

The init container copies `libkshim_core.so` from
`/opt/sambaflow/runtime/kshim_intfc/lib` to the node's
`/var/opt/sambaflow/runtime/kshim_intfc/lib` directory before SND starts.
SND mounts that directory at `/opt/sambaflow/runtime/kshim_intfc/lib` and uses
it as `LD_LIBRARY_PATH`.

Set `spec.kshimImage` for the init container and `spec.sndImage` for the main
container. DeviceConfig requires both fields. The main image's default entrypoint
must start SND. `spec.imageRepoSecret`, when set, applies to both images.

The main SND container requests one 1 GiB HugeTLB page for DMA. On each SND
worker, set `default_hugepagesz=1G` and preallocate a 1 GiB page on the NUMA node
SND uses for startup. The worker must advertise `hugepages-1Gi` as allocatable
before the pod can schedule.

The default installation creates the `sambanova-gpu-operator-snd` service account
and binds it to the `sambanova-gpu-operator-snd` ClusterRole in the operator
namespace. The role grants use of the OpenShift `privileged` SCC, which permits
host networking, host ports, hostPath volumes, and privileged containers.
For DeviceConfigs in other namespaces, an administrator must create the same
service account there and bind it to the SND ClusterRole with a RoleBinding in
that namespace.

SND uses host networking because it serves SNML gRPC on `127.0.0.1:50053`.
Client pods must run on the same node with `hostNetwork: true` and should set
`dnsPolicy: ClusterFirstWithHostNet`. They can then call `127.0.0.1:50053` directly.
Use non-overlapping DeviceConfig node selections so only one SND instance binds
that address on each node.

## SambaNova device plugin

The operator reconciles `device-plugin-<deviceconfig-name>` in the same namespace
as the DeviceConfig after creating or patching the SND DaemonSet, without
waiting for its pods to be ready. Both DaemonSets use the same KMM Module ready
label. The plugin uses host networking to call SND at `127.0.0.1:50053` and
mounts `/var/lib/kubelet/device-plugins` to register with kubelet.

Set the required `spec.devicePluginImage` field to the device plugin image.
Set `spec.imageRepoSecret` if the image requires registry credentials. The
image's default entrypoint must start the device plugin with the local SND
endpoint.

The default installation creates a ServiceAccount, ClusterRole, and RoleBinding
named `sambanova-gpu-operator-kmm-device-plugin`. The binding grants the service
account use of OpenShift's `privileged` SCC in the operator namespace. For
DeviceConfigs in other namespaces, create the same service account there and
bind it to the plugin's ClusterRole with a RoleBinding in that namespace.

When upgrading, the operator clears `spec.devicePlugin` from its KMM Modules.
KMM then removes the DaemonSets it previously managed.

## Project Distribution

Following the options to release and provide this solution to the users.

### By providing a bundle with all YAML files

1. Build the installer for the image built and published in the registry:

```sh
make build-installer IMG=<some-registry>/sambanova-gpu-operator:tag
```

**NOTE:** The makefile target mentioned above generates an 'install.yaml'
file in the dist directory. This file contains all the resources built
with Kustomize, which are necessary to install this project without its
dependencies.

2. Using the installer

Users can just run 'kubectl apply -f <URL for YAML BUNDLE>' to install
the project, i.e.:

```sh
kubectl apply -f https://raw.githubusercontent.com/<org>/sambanova-gpu-operator/<tag or branch>/dist/install.yaml
```

### By providing a Helm Chart

1. Build the chart using the optional helm plugin

```sh
operator-sdk edit --plugins=helm/v1-alpha
```

2. See that a chart was generated under 'dist/chart', and users
can obtain this solution from there.

**NOTE:** If you change the project, you need to update the Helm Chart
using the same command above to sync the latest changes. Furthermore,
if you create webhooks, you need to use the above command with
the '--force' flag and manually ensure that any custom configuration
previously added to 'dist/chart/values.yaml' or 'dist/chart/manager/manager.yaml'
is manually re-applied afterwards.

## Contributing
// TODO(user): Add detailed information on how you would like others to contribute to this project

**NOTE:** Run `make help` for more information on all potential `make` targets

More information can be found via the [Kubebuilder Documentation](https://book.kubebuilder.io/introduction.html)

## License

Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

