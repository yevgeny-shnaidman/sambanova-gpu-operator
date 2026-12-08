/*
Copyright 2022.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package kmmmodule

import (
	"fmt"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	kmmv1beta1 "github.com/rh-ecosystem-edge/kernel-module-management/api/v1beta1"
	sambanovav1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/constants"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"
)

var _ = Describe("setKMMModuleLoader", func() {
	It("KMM module creation - default input values", func() {
		mod := kmmv1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "moduleName",
				Namespace: "moduleNamespace",
			},
			TypeMeta: metav1.TypeMeta{
				Kind:       "Module",
				APIVersion: "kmm.sigs.x-k8s.io/v1beta1",
			},
		}
		input := sambanovav1alpha1.DeviceConfig{
			Spec: sambanovav1alpha1.DeviceConfigSpec{
				ReleaseVersion: "2.0",
				DriversImage:   "registry.example.com/sambanova/drivers",
			},
		}

		expectedYAMLFile, err := os.ReadFile("testdata/module_loader_test.yaml")
		Expect(err).To(BeNil())
		expectedMod := kmmv1beta1.Module{}
		expectedJSON, err := yaml.YAMLToJSON(expectedYAMLFile)
		Expect(err).To(BeNil())
		err = yaml.Unmarshal(expectedJSON, &expectedMod)
		Expect(err).To(BeNil())
		fmt.Printf("<%s>\n", expectedMod.Name)
		fmt.Printf("<%s>\n", expectedMod.Spec.ModuleLoader.Container.Modprobe.ModuleName)
		Expect(len(expectedMod.Spec.ModuleLoader.Container.KernelMappings)).To(Equal(1))

		expectedMod.Spec.ModuleLoader.Container.KernelMappings[0].ContainerImage = "registry.example.com/sambanova/drivers:2.0-$KERNEL_VERSION"

		expectedMod.Spec.ModuleLoader.Container.KernelMappings[0].Build.DockerfileConfigMap.Name = "dockerfile-" + input.Name
		expectedMod.Spec.ModuleLoader.Container.KernelMappings[0].Build.BuildArgs[0].Value = input.Spec.DriverVersion
		expectedMod.Spec.Selector = map[string]string{"feature.node.kubernetes.io/pci-2040.present": "true"}
		expectedMod.Spec.Tolerations[0].Key = constants.UpgradeTaintTolerationKey

		err = setKMMModuleLoader(&mod, &input)

		Expect(err).To(BeNil())
		Expect(mod).To(Equal(expectedMod))
	})

	It("KMM module creation - user input values", func() {
		mod := kmmv1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "moduleName",
				Namespace: "moduleNamespace",
			},
			TypeMeta: metav1.TypeMeta{
				Kind:       "Module",
				APIVersion: "kmm.sigs.x-k8s.io/v1beta1",
			},
		}
		input := sambanovav1alpha1.DeviceConfig{
			Spec: sambanovav1alpha1.DeviceConfigSpec{
				UseInTreeDrivers: false,
				ReleaseVersion:   "2.0",
				DriversImage:     "registry.example.com:5000/sambanova/drivers:ubi9",
				DriverVersion:    "some driver version",
				Selector:         map[string]string{"some label": "some label value"},
				ImageRepoSecret:  &v1.LocalObjectReference{Name: "image repo secret name"},
			},
		}

		expectedYAMLFile, err := os.ReadFile("testdata/module_loader_test.yaml")
		Expect(err).To(BeNil())
		expectedMod := kmmv1beta1.Module{}
		expectedJSON, err := yaml.YAMLToJSON(expectedYAMLFile)
		Expect(err).To(BeNil())
		err = yaml.Unmarshal(expectedJSON, &expectedMod)
		Expect(err).To(BeNil())
		fmt.Printf("<%s>\n", expectedMod.Name)
		fmt.Printf("<%s>\n", expectedMod.Spec.ModuleLoader.Container.Modprobe.ModuleName)
		Expect(len(expectedMod.Spec.ModuleLoader.Container.KernelMappings)).To(Equal(1))

		expectedMod.Spec.ModuleLoader.Container.Version = input.Spec.DriverVersion
		expectedMod.Spec.ModuleLoader.Container.KernelMappings[0].ContainerImage = "registry.example.com:5000/sambanova/drivers:ubi9-2.0-$KERNEL_VERSION"

		expectedMod.Spec.ModuleLoader.Container.KernelMappings[0].Build.DockerfileConfigMap.Name = "dockerfile-" + input.Name
		expectedMod.Spec.ModuleLoader.Container.KernelMappings[0].Build.BuildArgs[0].Value = "some driver version"

		expectedMod.Spec.Selector = map[string]string{"some label": "some label value"}
		expectedMod.Spec.ImageRepoSecret = &v1.LocalObjectReference{Name: "image repo secret name"}
		expectedMod.Spec.Tolerations[0].Key = constants.UpgradeTaintTolerationKey

		err = setKMMModuleLoader(&mod, &input)

		Expect(err).To(BeNil())
		Expect(mod).To(Equal(expectedMod))
	})
})

var _ = Describe("SetKMMModuleAsDesired", func() {
	It("clears the legacy KMM device plugin configuration", func() {
		scheme := runtime.NewScheme()
		Expect(sambanovav1alpha1.AddToScheme(scheme)).To(Succeed())
		mod := &kmmv1beta1.Module{
			ObjectMeta: metav1.ObjectMeta{Name: "gpu", Namespace: "operator"},
			Spec: kmmv1beta1.ModuleSpec{DevicePlugin: &kmmv1beta1.DevicePluginSpec{
				Container: kmmv1beta1.DevicePluginContainerSpec{Image: "legacy-plugin"},
			}},
		}
		devConfig := &sambanovav1alpha1.DeviceConfig{
			ObjectMeta: metav1.ObjectMeta{Name: mod.Name, Namespace: mod.Namespace},
			Spec: sambanovav1alpha1.DeviceConfigSpec{
				ReleaseVersion:    "2.0",
				DevicePluginImage: "registry.example.com/device-plugin:v1",
				DriversImage:      "registry.example.com/drivers",
			},
		}

		Expect(NewKMMModule(nil, scheme).SetKMMModuleAsDesired(mod, devConfig)).To(Succeed())
		Expect(mod.Spec.DevicePlugin).To(BeNil())
		Expect(mod.Spec.ModuleLoader).NotTo(BeNil())
	})
})
