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

On OpenShift, follow this order for both deployment methods.

1. Install the Node Feature Discovery (NFD) and Kernel Module Management
   (KMM) Operators. Verify both are running, PCI discovery is enabled, and
   the namespaced `NodeFeatureRule` CRD is available.
2. Apply the [NodeFeatureRule](#node-feature-discovery) in the SambaNova
   GPU Operator namespace and verify that NFD labels the intended workers.
3. **Only after verifying the labels**, apply the
   [MachineConfig and MachineConfigPool](#configure-kernel-boot-parameters-on-openshift).
4. Wait for the pool to finish updating before deploying the SambaNova GPU Operator.

### Apply the NodeFeatureRule

From the repository root, check your cluster context and create the operator namespace.

```sh
oc config current-context
oc create namespace sambanova-gpu-operator --dry-run=client -o yaml | oc apply -f -
```

Choose the command for your deployment method. For **Make**, use the same
name prefix as `config/default` so `make deploy` reapplies the existing rule.

```sh
sed 's/^  name: gpu-label-nfd-rule$/  name: sambanova-gpu-operator-gpu-label-nfd-rule/' config/nfd/nodefeaturerule.yaml | oc apply -f -
```

For **OLM**, apply the standalone rule.

```sh
oc apply -n sambanova-gpu-operator -k config/nfd
```

The MachineConfigPool uses both labels below to select nodes. Wait until
the command lists the intended GPU workers before continuing.

```sh
oc get nodes -l 'node-role.kubernetes.io/worker=,feature.node.kubernetes.io/sambanova-gpu=true'
```

### Configure kernel boot parameters on OpenShift

SambaNova recommends the following kernel arguments for GPU workers.
Use `iommu=off` on all CPU vendors and `module.sig_enforce=1` only
with signed builds.

**Replace `<N>` before applying this YAML.** For each host, divide its RAM
in GB by 3, round down to a whole number, and cap the result at 512.
For example, a worker with 768 GB of RAM needs `hugepages=256`.

All workers in the pool receive
the same kernel arguments. If hosts require different page counts, use
separate pools with distinct selectors and a matching MachineConfig for
each count.

```yaml
apiVersion: machineconfiguration.openshift.io/v1
kind: MachineConfig
metadata:
  name: 99-sambanova-gpu-hugepages
  labels:
    machineconfiguration.openshift.io/role: sambanova-gpu
spec:
  kernelArguments:
    - "transparent_hugepage=never"
    - "default_hugepagesz=1G"
    - "hugepagesz=1G"
    - "hugepages=<N>"
    - "vfio-pci.disable_idle_d3=1"
    - "pcie_ports=native"
    - "iommu=off"
    - "module.sig_enforce=1"
---
apiVersion: machineconfiguration.openshift.io/v1
kind: MachineConfigPool
metadata:
  name: sambanova-gpu
spec:
  machineConfigSelector:
    matchExpressions:
      - key: machineconfiguration.openshift.io/role
        operator: In
        values:
          - worker
          - sambanova-gpu
  nodeSelector:
    matchLabels:
      node-role.kubernetes.io/worker: ""
      feature.node.kubernetes.io/sambanova-gpu: "true"
```

Save the completed YAML above as `sambanova-kernel.yaml` and apply it.
Before deploying the operator, verify that the pool includes the expected
workers, `UPDATED` is `True`, and `UPDATING` and `DEGRADED` are `False`.

```sh
oc apply -f sambanova-kernel.yaml
oc get mcp sambanova-gpu
```

### Deploy the operator

Run these commands from the repository root. Check the current Kubernetes
context and set `IMG` to the operator image you already built and pushed.
Replace the example with an image your cluster can pull.

```sh
kubectl config current-context
IMG=quay.io/my-org/sambanova-gpu-operator:v0.0.1
```

Choose one installation method per cluster.

#### 1. Deploy directly with Make

```sh
make deploy IMG="$IMG"
```

This applies `config/default`, including the namespace, DeviceConfig CRD,
RBAC, manager configuration, controller Deployment, and NodeFeatureRule.
The CRD is included, so you can skip `make install`.

#### 2. Deploy an OLM bundle

This method requires Operator Lifecycle Manager (OLM) on the cluster.
Choose a bundle repository you can push to and the cluster can pull from.
The bundle references the operator image in `IMG`.

```sh
VERSION=0.0.1
BUNDLE_IMG="quay.io/my-org/sambanova-gpu-operator-bundle:v$VERSION"
make bundle IMG="$IMG" PROJECT_VERSION="$VERSION"
make bundle-build BUNDLE_IMG="$BUNDLE_IMG"
docker push "$BUNDLE_IMG"
```

`make bundle` downloads the pinned Operator SDK and validates the bundle.
Use the `sambanova-gpu-operator` namespace because the bundled RoleBindings
reference service accounts there. The generated bundle omits the
NodeFeatureRule, so keep the rule applied during setup.

```sh
./bin/operator-sdk-v1.42.0 run bundle "$BUNDLE_IMG" \
  --namespace sambanova-gpu-operator --install-mode AllNamespaces --timeout 5m
kubectl get csv -n sambanova-gpu-operator
```

Check that the `sambanova-gpu-operator` ClusterServiceVersion reaches
the `Succeeded` phase.

#### Verify either deployment

```sh
kubectl rollout status -n sambanova-gpu-operator deployment/sambanova-gpu-operator-controller-manager
```

On OpenShift, use the following command to check the rule in the operator's
namespace. Replace `kubeconfig` with the path to your cluster configuration.

```sh
KUBECONFIG=kubeconfig oc get nodefeaturerules -n sambanova-gpu-operator
```

Example output after `make deploy` (the age will vary):

```text
NAME                                        AGE
sambanova-gpu-operator-gpu-label-nfd-rule   15d
```

For the bundle installation, expect `gpu-label-nfd-rule` in the same
namespace. Applying `config/nfd` directly skips the name prefix added by
`config/default`.

#### Manager configuration

Manager settings are read from `config/manager/controller_manager_config.yaml`.
Kustomize generates a ConfigMap from this file, mounts it at
`/controller_manager_config.yaml`, and passes that path to the operator through
`--config`. It configures health probes on `:8081`, metrics on
`127.0.0.1:8080`, and leader election. Metrics are available only inside the pod;
the default deployment does not expose a metrics Service. After editing the
configuration, redeploy with the same `IMG` or publish an updated bundle.
The ConfigMap name includes a content hash, so changes trigger a rollout.

#### Create a DeviceConfig

Review the sample values in `config/samples` before applying them.

```sh
kubectl apply -n sambanova-gpu-operator -k config/samples/
```

### Uninstall the operator

If you applied the sample, remove it first.

```sh
kubectl delete -n sambanova-gpu-operator -k config/samples/
```

For a direct deployment, the following command deletes the namespace and
the DeviceConfig CRD, including its instances. Check for other workloads
in the namespace and back up any resources you need before proceeding.

```sh
make undeploy
```

For an OLM installation, remove the operator and the separately applied rule.
Use `--delete-all=false` to retain the CRD and OperatorGroup.

```sh
./bin/operator-sdk-v1.42.0 cleanup sambanova-gpu-operator -n sambanova-gpu-operator --delete-all=false
kubectl delete -k config/nfd
```

## Node Feature Discovery

The [NodeFeatureRule manifest](config/nfd/nodefeaturerule.yaml) contains the following rule.

```yaml
apiVersion: nfd.k8s-sigs.io/v1alpha1
kind: NodeFeatureRule
metadata:
  name: gpu-label-nfd-rule
  namespace: sambanova-gpu-operator
  labels:
    app.kubernetes.io/name: sambanova-gpu-operator
spec:
  rules:
  - name: sambanova-gpu
    labels:
      feature.node.kubernetes.io/sambanova-gpu: "true"
    matchFeatures:
    - feature: pci.device
      matchExpressions:
        vendor: {op: In, value: ["1e0d"]}
        device: {op: In, value: ["0005"]}
```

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

For an OLM bundle, follow [Deploy an OLM bundle](#2-deploy-an-olm-bundle).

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

