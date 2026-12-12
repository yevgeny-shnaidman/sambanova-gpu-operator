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

package main

import (
	"flag"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/klog/v2/textlogger"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	kmmv1beta1 "github.com/rh-ecosystem-edge/kernel-module-management/api/v1beta1"
	dcv1alpha1 "github.com/yevgeny-shnaidman/sambanova-gpu-operator/api/v1alpha1"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/cmd"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/config"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/controllers"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/daemonset"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/filter"
	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/kmmmodule"

	"github.com/yevgeny-shnaidman/sambanova-gpu-operator/internal/upgrade"
	//+kubebuilder:scaffold:imports
)

var (
	GitCommit = "undefined"
	Version   = "undefined"
	scheme    = runtime.NewScheme()
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(dcv1alpha1.AddToScheme(scheme))
	utilruntime.Must(kmmv1beta1.AddToScheme(scheme))
	//+kubebuilder:scaffold:scheme
}

func main() {
	logConfig := textlogger.NewConfig()
	logConfig.AddFlags(flag.CommandLine)

	var configFile string

	flag.StringVar(&configFile, "config", "", "The path to the configuration file.")

	flag.Parse()

	logger := textlogger.NewLogger(logConfig).WithName("sambanova-gpu")

	ctrl.SetLogger(logger)

	setupLogger := logger.WithName("setup")

	setupLogger.Info("Creating manager", "version", Version, "git commit", GitCommit)

	setupLogger.Info("Parsing configuration file", "path", configFile)

	cfg, err := config.ParseFile(configFile)
	if err != nil {
		cmd.FatalError(setupLogger, err, "could not parse the configuration file", "path", configFile)
	}

	options := cfg.ManagerOptions()
	options.Scheme = scheme
	podSelector, err := filter.PodReadinessSelector()
	if err != nil {
		cmd.FatalError(setupLogger, err, "unable to create pod label selector")
	}
	options.Cache.ByObject = map[client.Object]cache.ByObject{
		&corev1.Pod{}: {Label: podSelector},
	}
	// Read node labels directly so consecutive pod events see prior node patches.
	options.Client.Cache = &client.CacheOptions{
		DisableFor: []client.Object{&corev1.Node{}},
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), *options)
	if err != nil {
		cmd.FatalError(setupLogger, err, "unable to create manager")
	}

	kubeClient := mgr.GetClient()
	kmmHandler := kmmmodule.NewKMMModule(kubeClient, scheme)
	daemonSetHandler := daemonset.NewDaemonSet(scheme)
	upgradeHandler := upgrade.NewUpgradeAPI(kubeClient)

	filter := filter.New(kubeClient)
	dcr := controllers.NewDeviceConfigReconciler(
		kubeClient,
		kmmHandler,
		daemonSetHandler,
		upgradeHandler,
		filter,
		scheme)
	if err = dcr.SetupWithManager(mgr); err != nil {
		cmd.FatalError(setupLogger, err, "unable to create controller", "name", controllers.DeviceConfigReconcilerName)
	}

	prr := controllers.NewPodReadinessReconciler(kubeClient)
	if err = prr.SetupWithManager(mgr); err != nil {
		cmd.FatalError(setupLogger, err, "unable to create controller", "name", controllers.PodReadinessReconcilerName)
	}

	ctx := ctrl.SetupSignalHandler()

	//+kubebuilder:scaffold:builder

	if err = mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		cmd.FatalError(setupLogger, err, "unable to set up health check")
	}
	if err = mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		cmd.FatalError(setupLogger, err, "unable to set up ready check")
	}

	setupLogger.Info("starting manager")
	if err = mgr.Start(ctx); err != nil {
		cmd.FatalError(setupLogger, err, "problem running manager")
	}
}
