package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	osconfv1 "github.com/openshift/api/config/v1"
	routev1 "github.com/openshift/api/route/v1"
	secv1 "github.com/openshift/api/security/v1"
	templatev1 "github.com/openshift/api/template/v1"
	promv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	apiregv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	cdiv1beta1 "kubevirt.io/containerized-data-importer-api/pkg/apis/core/v1beta1"
	lifecycleapi "kubevirt.io/controller-lifecycle-operator-sdk/api"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/config"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	sspv1beta2 "kubevirt.io/ssp-operator/api/v1beta2"
	sspv1beta3 "kubevirt.io/ssp-operator/api/v1beta3"
	"kubevirt.io/ssp-operator/internal/architecture"
	"kubevirt.io/ssp-operator/internal/common"
	"kubevirt.io/ssp-operator/tests/env"
)

var (
	topologyMode           = osconfv1.HighlyAvailableTopologyMode
	testScheme             *runtime.Scheme
	sspDeploymentName      = "ssp-operator"
	sspDeploymentNamespace = "kubevirt"
	sspWebhookServiceName  = "ssp-webhook-service"
)

const (
	arm     = "arm"
	aarch64 = "aarch64"
)

type TestSuiteStrategy interface {
	Init()
	Cleanup()

	GetName() string
	GetNamespace() string
	GetTemplatesNamespace() string
	GetValidatorReplicas() int
	GetSSPDeploymentName() string
	GetSSPDeploymentNameSpace() string
	GetSSPWebhookServiceName() string

	GetVersionLabel() string
	GetPartOfLabel() string

	RevertToOriginalSspCr()
	SkipSspUpdateTestsIfNeeded()
	SkipUnlessHighlyAvailableTopologyMode()
	SkipUnlessSingleReplicaTopologyMode()
	SkipIfUpgradeLane()
}

type newSspStrategy struct {
	ssp *sspv1beta3.SSP
}

var _ TestSuiteStrategy = &newSspStrategy{}

func (s *newSspStrategy) Init() {
	validateDeploymentExists()

	Eventually(func() error {
		namespaceObj := &core.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: s.GetNamespace(),
				Labels: map[string]string{
					"openshift.io/cluster-monitoring": "true",
				},
			}}
		return apiClient.Create(ctx, namespaceObj)
	}, env.Timeout(), time.Second).ShouldNot(HaveOccurred())

	Eventually(func() error {
		namespaceObj := &core.Namespace{ObjectMeta: metav1.ObjectMeta{Name: s.GetTemplatesNamespace()}}
		return apiClient.Create(ctx, namespaceObj)
	}, env.Timeout(), time.Second).ShouldNot(HaveOccurred())

	newSsp := &sspv1beta3.SSP{
		ObjectMeta: metav1.ObjectMeta{
			Name:      s.GetName(),
			Namespace: s.GetNamespace(),
			Labels: map[string]string{
				common.AppKubernetesNameLabel:      "ssp-cr",
				common.AppKubernetesManagedByLabel: "ssp-test-strategy",
				common.AppKubernetesPartOfLabel:    "hyperconverged-cluster",
				common.AppKubernetesVersionLabel:   "v0.0.0-test",
				common.AppKubernetesComponentLabel: common.AppComponentSchedule.String(),
			},
		},
		Spec: sspv1beta3.SSPSpec{
			TemplateValidator: &sspv1beta3.TemplateValidator{
				Replicas: ptr.To(int32(s.GetValidatorReplicas())),
			},
			CommonTemplates: sspv1beta3.CommonTemplates{
				Namespace: s.GetTemplatesNamespace(),
			},
			TokenGenerationService: &sspv1beta3.TokenGenerationService{
				Enabled: true,
			},
		},
	}

	Eventually(func() error {
		return apiClient.Create(ctx, newSsp)
	}, env.Timeout(), time.Second).ShouldNot(HaveOccurred())
	s.ssp = newSsp
}

func (s *newSspStrategy) Cleanup() {
	if env.ShouldSkipCleanupAfterTests() {
		return
	}

	if s.ssp != nil {
		err := apiClient.Delete(ctx, s.ssp)
		expectSuccessOrNotFound(err)
		waitForDeletion(client.ObjectKey{
			Name:      s.GetName(),
			Namespace: s.GetNamespace(),
		}, &sspv1beta3.SSP{})
	}

	err1 := apiClient.Delete(ctx, &core.Namespace{ObjectMeta: metav1.ObjectMeta{Name: s.GetNamespace()}})
	err2 := apiClient.Delete(ctx, &core.Namespace{ObjectMeta: metav1.ObjectMeta{Name: s.GetTemplatesNamespace()}})
	expectSuccessOrNotFound(err1)
	expectSuccessOrNotFound(err2)

	waitForDeletion(client.ObjectKey{Name: s.GetNamespace()}, &core.Namespace{})
	waitForDeletion(client.ObjectKey{Name: s.GetTemplatesNamespace()}, &core.Namespace{})
}

func (s *newSspStrategy) GetName() string {
	return "test-ssp"
}

func (s *newSspStrategy) GetNamespace() string {
	const testNamespace = "ssp-operator-functests"
	return testNamespace
}

func (s *newSspStrategy) GetTemplatesNamespace() string {
	const commonTemplatesTestNS = "ssp-operator-functests-templates"
	return commonTemplatesTestNS
}

func (s *newSspStrategy) GetValidatorReplicas() int {
	const templateValidatorReplicas = 2
	return templateValidatorReplicas
}

func (s *newSspStrategy) GetVersionLabel() string {
	return s.ssp.Labels[common.AppKubernetesVersionLabel]
}
func (s *newSspStrategy) GetPartOfLabel() string {
	return s.ssp.Labels[common.AppKubernetesPartOfLabel]
}

func (s *newSspStrategy) GetSSPDeploymentName() string {
	return sspDeploymentName
}

func (s *newSspStrategy) GetSSPDeploymentNameSpace() string {
	return sspDeploymentNamespace
}

func (s *newSspStrategy) GetSSPWebhookServiceName() string {
	return sspWebhookServiceName
}

func (s *newSspStrategy) RevertToOriginalSspCr() {
	waitForSspDeletionIfNeeded(s.ssp)
	createOrUpdateSsp(s.ssp)
	waitUntilDeployed()
}

func (s *newSspStrategy) SkipSspUpdateTestsIfNeeded() {
	// Do not skip SSP update tests in this strategy
}

func (s *newSspStrategy) SkipUnlessSingleReplicaTopologyMode() {
	if topologyMode != osconfv1.SingleReplicaTopologyMode {
		Skip("Tests that are specific for SingleReplicaTopologyMode are disabled", 1)
	}
}

func (s *newSspStrategy) SkipUnlessHighlyAvailableTopologyMode() {
	if topologyMode != osconfv1.HighlyAvailableTopologyMode {
		Skip("Tests that are specific for HighlyAvailableTopologyMode are disabled", 1)
	}
}

func (s *newSspStrategy) SkipIfUpgradeLane() {
	skipIfUpgradeLane()
}

func skipIfUpgradeLane() {
	if env.IsUpgradeLane() {
		Skip("Skipping in Upgrade Lane", 1)
	}
}

type existingSspStrategy struct {
	Name      string
	Namespace string

	ssp *sspv1beta3.SSP
}

var _ TestSuiteStrategy = &existingSspStrategy{}

func (s *existingSspStrategy) Init() {
	existingSsp := &sspv1beta3.SSP{}
	err := apiClient.Get(ctx, client.ObjectKey{Name: s.Name, Namespace: s.Namespace}, existingSsp)
	Expect(err).ToNot(HaveOccurred())

	templatesNamespace := existingSsp.Spec.CommonTemplates.Namespace
	Expect(apiClient.Get(ctx, client.ObjectKey{Name: templatesNamespace}, &core.Namespace{})).To(Succeed())

	validateDeploymentExists()

	s.ssp = existingSsp

	if s.sspModificationDisabled() {
		return
	}

	// Try to modify the SSP and check if it is not reverted by another operator
	defer s.RevertToOriginalSspCr()

	newReplicasCount := int32(2)
	if existingSsp.Spec.TemplateValidator != nil && existingSsp.Spec.TemplateValidator.Replicas != nil {
		newReplicasCount = *existingSsp.Spec.TemplateValidator.Replicas + int32(1)
	}
	updateSsp(func(foundSsp *sspv1beta3.SSP) {
		if existingSsp.Spec.TemplateValidator != nil {
			foundSsp.Spec.TemplateValidator.Replicas = &newReplicasCount
		} else {
			foundSsp.Spec.TemplateValidator = &sspv1beta3.TemplateValidator{
				Replicas: &newReplicasCount,
			}
		}
	})

	Consistently(func() bool {
		return getSsp().Spec.TemplateValidator != nil &&
			getSsp().Spec.TemplateValidator.Replicas != nil &&
			*getSsp().Spec.TemplateValidator.Replicas == newReplicasCount
	}, 20*time.Second, time.Second).Should(BeTrue(),
		"The SSP CR was modified outside of the test. "+
			"If the CR is managed by a controller, consider disabling modification tests by setting "+
			"SKIP_UPDATE_SSP_TESTS=true")
}

func (s *existingSspStrategy) Cleanup() {
	if s.ssp != nil {
		s.RevertToOriginalSspCr()
	}
}

func (s *existingSspStrategy) GetName() string {
	return s.Name
}

func (s *existingSspStrategy) GetNamespace() string {
	return s.Namespace
}

func (s *existingSspStrategy) GetTemplatesNamespace() string {
	if s.ssp == nil {
		panic("Strategy is not initialized")
	}
	return s.ssp.Spec.CommonTemplates.Namespace
}

func (s *existingSspStrategy) GetValidatorReplicas() int {
	if s.ssp == nil || s.ssp.Spec.TemplateValidator == nil || s.ssp.Spec.TemplateValidator.Replicas == nil {
		panic("Strategy is not initialized")
	}
	return int(*s.ssp.Spec.TemplateValidator.Replicas)
}

func (s *existingSspStrategy) GetVersionLabel() string {
	return s.ssp.Labels[common.AppKubernetesVersionLabel]
}
func (s *existingSspStrategy) GetPartOfLabel() string {
	return s.ssp.Labels[common.AppKubernetesPartOfLabel]
}

func (s *existingSspStrategy) GetSSPDeploymentName() string {
	return sspDeploymentName
}

func (s *existingSspStrategy) GetSSPDeploymentNameSpace() string {
	return sspDeploymentNamespace
}

func (s *existingSspStrategy) GetSSPWebhookServiceName() string {
	return sspWebhookServiceName
}

func (s *existingSspStrategy) RevertToOriginalSspCr() {
	waitForSspDeletionIfNeeded(s.ssp)
	createOrUpdateSsp(s.ssp)
	waitUntilDeployed()
}

func (s *existingSspStrategy) SkipSspUpdateTestsIfNeeded() {
	if s.sspModificationDisabled() {
		Skip("Tests that update SSP CR are disabled", 1)
	}
}

func (s *existingSspStrategy) sspModificationDisabled() bool {
	return env.SkipUpdateSspTests()
}

func (s *existingSspStrategy) SkipUnlessSingleReplicaTopologyMode() {
	if topologyMode != osconfv1.SingleReplicaTopologyMode {
		Skip("Tests that are specific for HighlyAvailableTopologyMode are disabled", 1)
	}
}

func (s *existingSspStrategy) SkipUnlessHighlyAvailableTopologyMode() {
	if topologyMode != osconfv1.HighlyAvailableTopologyMode {
		Skip("Tests that are specific for SingleReplicaTopologyMode are disabled", 1)
	}
}

func (s *existingSspStrategy) SkipIfUpgradeLane() {
	skipIfUpgradeLane()
}

var (
	apiClient          client.Client
	coreClient         *kubernetes.Clientset
	apiServerHostname  string
	ctx                context.Context
	strategy           TestSuiteStrategy
	sspListerWatcher   cache.ListerWatcherWithContext
	portForwarder      PortForwarder
	nodeArchitecture   string
	clusterMachineType string
	templatesSuffix    string
)

var _ = BeforeSuite(func() {
	existingCrName := env.ExistingCrName()
	if existingCrName == "" {
		strategy = &newSspStrategy{}
	} else {
		existingCrNamespace := env.ExistingCrNamespace()
		Expect(existingCrNamespace).ToNot(BeEmpty(), "Existing CR Namespace needs to be defined")
		strategy = &existingSspStrategy{Name: existingCrName, Namespace: existingCrNamespace}
	}

	ctrl.SetLogger(zap.New(zap.WriteTo(GinkgoWriter), zap.UseDevMode(true)))

	fmt.Printf("timeout set to %d minutes\n", env.Timeout())
	fmt.Printf("short timeout set to %d minutes\n", env.ShortTimeout())

	if envTopologyMode, set := env.TopologyMode(); set {
		topologyMode = envTopologyMode
		fmt.Printf("TopologyMode set to %s\n", envTopologyMode)
	}

	if envSspDeploymentName := env.SspDeploymentName(); envSspDeploymentName != "" {
		sspDeploymentName = envSspDeploymentName
		fmt.Printf("SspDeploymentName set to %s\n", envSspDeploymentName)
	}

	if envSspDeploymentNamespace := env.SspDeploymentNamespace(); envSspDeploymentNamespace != "" {
		sspDeploymentNamespace = envSspDeploymentNamespace
		fmt.Printf("SspDeploymentNamespace set to %s\n", envSspDeploymentNamespace)
	}

	if envSspWebhookServiceName := env.SspWebhookServiceName(); envSspWebhookServiceName != "" {
		sspWebhookServiceName = envSspWebhookServiceName
		fmt.Printf("SspWebhookServiceName set to %s\n", envSspWebhookServiceName)
	}

	testScheme = runtime.NewScheme()
	setupApiClient()
	strategy.Init()

	nodeArchitecture = retrieveNodeArchitecture()
	clusterMachineType = retrieveQemuMachineType(nodeArchitecture)
	templatesSuffix = retrieveTemplatesSuffix(nodeArchitecture)

	// Wait to finish deployment before running any tests
	waitUntilDeployed()
})

var _ = AfterSuite(func() {
	strategy.Cleanup()
})

func expectSuccessOrNotFound(err error) {
	if err != nil && !errors.IsNotFound(err) {
		ExpectWithOffset(1, err).ToNot(HaveOccurred())
	}
}

func setupApiClient() {
	Expect(sspv1beta2.AddToScheme(testScheme)).ToNot(HaveOccurred())
	Expect(sspv1beta3.AddToScheme(testScheme)).ToNot(HaveOccurred())
	Expect(promv1.AddToScheme(testScheme)).ToNot(HaveOccurred())
	Expect(templatev1.Install(testScheme)).ToNot(HaveOccurred())
	Expect(secv1.Install(testScheme)).ToNot(HaveOccurred())
	Expect(cdiv1beta1.AddToScheme(testScheme)).ToNot(HaveOccurred())
	Expect(apiregv1.AddToScheme(testScheme)).NotTo(HaveOccurred())
	Expect(clientgoscheme.AddToScheme(testScheme)).ToNot(HaveOccurred())
	Expect(os.Setenv(kubevirtv1.KubeVirtClientGoSchemeRegistrationVersionEnvVar, "v1")).ToNot(HaveOccurred())
	Expect(kubevirtv1.AddToScheme(testScheme)).ToNot(HaveOccurred())
	Expect(routev1.Install(testScheme)).ToNot(HaveOccurred())

	cfg, err := config.GetConfig()
	Expect(err).ToNot(HaveOccurred())

	apiServerHostname = cfg.Host

	apiClient, err = client.New(cfg, client.Options{Scheme: testScheme})
	Expect(err).ToNot(HaveOccurred())
	coreClient, err = kubernetes.NewForConfig(cfg)
	Expect(err).ToNot(HaveOccurred())

	portForwarder = NewPortForwarder(cfg, coreClient.CoreV1().RESTClient())

	ctx = context.Background()
	sspListerWatcher = createSspListerWatcher(cfg)
}

func createSspListerWatcher(cfg *rest.Config) cache.ListerWatcherWithContext {
	sspGvk, err := apiutil.GVKForObject(&sspv1beta3.SSP{}, testScheme)
	Expect(err).ToNot(HaveOccurred())

	httpClient, err := rest.HTTPClientFor(cfg)
	Expect(err).ToNot(HaveOccurred())

	restClient, err := apiutil.RESTClientForGVK(sspGvk, false, false, cfg, serializer.NewCodecFactory(testScheme), httpClient)
	Expect(err).ToNot(HaveOccurred())

	return cache.NewListWatchFromClient(restClient, "ssps", strategy.GetNamespace(), fields.Everything())
}

func getSspV1Beta2() *sspv1beta2.SSP {
	key := client.ObjectKey{Name: strategy.GetName(), Namespace: strategy.GetNamespace()}
	foundSsp := &sspv1beta2.SSP{}
	Expect(apiClient.Get(ctx, key, foundSsp)).ToNot(HaveOccurred())
	return foundSsp
}

func getSsp() *sspv1beta3.SSP {
	key := client.ObjectKey{Name: strategy.GetName(), Namespace: strategy.GetNamespace()}
	foundSsp := &sspv1beta3.SSP{}
	Expect(apiClient.Get(ctx, key, foundSsp)).ToNot(HaveOccurred())
	foundSsp.SetGroupVersionKind(sspv1beta3.GroupVersion.WithKind("SSP"))
	return foundSsp
}

func getTemplateValidatorDeployment() *apps.Deployment {
	key := client.ObjectKey{Name: "virt-template-validator", Namespace: strategy.GetNamespace()}
	deployment := &apps.Deployment{}
	Expect(apiClient.Get(ctx, key, deployment)).ToNot(HaveOccurred())
	return deployment
}

func waitUntilDeployed() {
	defer logSSPPanicHandler()

	// If SSP will not be in "deployed" state in 10 minutes, we want to abort the whole test suite.
	NewGomega(AbortSuite).EventuallyWithOffset(1, func(g Gomega) {
		ssp := getSsp()
		g.Expect(ssp.Status.ObservedGeneration).To(Equal(ssp.Generation))
		g.Expect(ssp.Status.Phase).To(Equal(lifecycleapi.PhaseDeployed))
	}, env.Timeout(), time.Second).Should(Succeed())
}

// createVmWithWebhookRetry tries to create the VM, and retires if the webhook is not reachable.
// Webhook may not be reachable for a short time during running tests, when template-validator pods
// are recreated.
func createVmWithWebhookRetry(vm *kubevirtv1.VirtualMachine, createOpts ...client.CreateOption) {
	EventuallyWithOffset(1, func() error {
		err := apiClient.Create(ctx, vm, createOpts...)
		// When the API server can't reach a webhook, it returns InternalError.
		if errors.IsInternalError(err) {
			return err
		}
		// Intentionally using Expect() in Eventually() to fail the whole loop.
		Expect(err).ToNot(HaveOccurred(), "Failed to create VM: %s", vm.Name)
		return nil
	}, env.ShortTimeout(), time.Second).Should(Succeed())
}

func waitForDeletion(key client.ObjectKey, obj client.Object) {
	EventuallyWithOffset(1, func() error {
		return apiClient.Get(ctx, key, obj)
	}, env.Timeout(), time.Second).Should(MatchError(errors.IsNotFound, "errors.IsNotFound"))
}

// waitForSspDeletionOrAbort aborts the whole test suite if object is not deleted in env.Timeout time.
func waitForSspDeletionOrAbort(sspObj *sspv1beta3.SSP) {
	defer logSSPPanicHandler()

	key := client.ObjectKey{Name: sspObj.Name, Namespace: sspObj.Namespace}
	NewGomega(AbortSuite).EventuallyWithOffset(1, func() error {
		return apiClient.Get(ctx, key, &sspv1beta3.SSP{})
	}, env.Timeout(), time.Second).Should(MatchError(errors.IsNotFound, "errors.IsNotFound"))
}

func waitForSspDeletionIfNeeded(sspObj *sspv1beta3.SSP) {
	defer logSSPPanicHandler()

	key := client.ObjectKey{Name: sspObj.Name, Namespace: sspObj.Namespace}
	NewGomega(AbortSuite).Eventually(func() error {
		foundSsp := &sspv1beta3.SSP{}
		err := apiClient.Get(ctx, key, foundSsp)
		if errors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if foundSsp.DeletionTimestamp != nil {
			return fmt.Errorf("waiting for SSP CR deletion")
		}
		return nil
	}, env.Timeout(), time.Second).ShouldNot(HaveOccurred())
}

func logSSPPanicHandler() {
	// If the below check fails, output the SSP object to log.
	// Its .status.conditions can be helpful.

	rec := recover()
	if rec == nil {
		return
	}

	ssp := &sspv1beta3.SSP{}
	err := apiClient.Get(ctx, client.ObjectKey{
		Name:      strategy.GetName(),
		Namespace: strategy.GetNamespace(),
	}, ssp)
	if err != nil {
		_, _ = fmt.Fprintf(GinkgoWriter, "Could not get SSP object: %s\n", err.Error())
		panic(rec)
	}

	sspJson, err := json.MarshalIndent(ssp, "", "    ")
	if err != nil {
		_, _ = fmt.Fprintf(GinkgoWriter, "Could not convert SSP to JSON: %s\n", err.Error())
		panic(rec)
	}

	_, _ = fmt.Fprintf(GinkgoWriter, "SSP object:\n%s\n", sspJson)
	panic(rec)
}

func validateDeploymentExists() {
	err := apiClient.Get(ctx, client.ObjectKey{Name: sspDeploymentName, Namespace: sspDeploymentNamespace}, &apps.Deployment{})
	Expect(err).ToNot(HaveOccurred(), fmt.Sprintf("SSP deployment does not exist under given name and namespace, check %s and %s",
		env.SspDeploymentName(), env.SspDeploymentNamespace()))
}

func createOrUpdateSsp(sspObj *sspv1beta3.SSP) {
	key := client.ObjectKey{
		Name:      sspObj.Name,
		Namespace: sspObj.Namespace,
	}
	Eventually(func() error {
		foundSsp := &sspv1beta3.SSP{}
		err := apiClient.Get(ctx, key, foundSsp)
		if err == nil {
			isEqual := reflect.DeepEqual(foundSsp.Spec, sspObj.Spec) &&
				reflect.DeepEqual(foundSsp.ObjectMeta.Annotations, sspObj.ObjectMeta.Annotations) &&
				reflect.DeepEqual(foundSsp.ObjectMeta.Labels, sspObj.ObjectMeta.Labels)
			if isEqual {
				return nil
			}
			foundSsp.Spec = sspObj.Spec
			foundSsp.Annotations = sspObj.Annotations
			foundSsp.Labels = sspObj.Labels
			return apiClient.Update(ctx, foundSsp)
		}
		if errors.IsNotFound(err) {
			newSsp := &sspv1beta3.SSP{
				ObjectMeta: metav1.ObjectMeta{
					Name:        sspObj.Name,
					Namespace:   sspObj.Namespace,
					Annotations: sspObj.Annotations,
					Labels:      sspObj.Labels,
				},
				Spec: sspObj.Spec,
			}
			return apiClient.Create(ctx, newSsp)
		}
		return err
	}, env.Timeout(), time.Second).ShouldNot(HaveOccurred())
}

func triggerReconciliation() {
	updateSsp(func(foundSsp *sspv1beta3.SSP) {
		if foundSsp.GetAnnotations() == nil {
			foundSsp.SetAnnotations(map[string]string{})
		}

		foundSsp.GetAnnotations()["forceReconciliation"] = ""
	})

	updateSsp(func(foundSsp *sspv1beta3.SSP) {
		delete(foundSsp.GetAnnotations(), "forceReconciliation")
	})

	// Wait a second to give time for operator to notice the change
	time.Sleep(time.Second)

	waitUntilDeployed()
}

func TestFunctional(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Functional test suite")
}

func retrieveNodeArchitecture() string {
	nodeList := &core.NodeList{}
	err := apiClient.List(ctx, nodeList)
	Expect(err).NotTo(HaveOccurred(), "Failed to list nodes")
	nodes := nodeList.Items
	Expect(nodes).NotTo(BeEmpty(), "No nodes found")
	arch := nodes[0].Status.NodeInfo.Architecture
	Expect(arch).To(BeElementOf([]string{
		string(architecture.S390X),
		string(architecture.AMD64),
		string(architecture.PPC64LE),
		arm,
		string(architecture.ARM64),
		aarch64,
		"ppc64le"}), "Unsupported architecture")

	return arch
}

func retrieveQemuMachineType(arch string) string {
	switch arch {
	case string(architecture.AMD64):
		return "q35"
	case string(architecture.S390X):
		return "s390-ccw-virtio"
	case string(architecture.PPC64LE):
		return "pseries"
	default:
		return "virt"
	}
}

func retrieveTemplatesSuffix(arch string) string {
	if arch == string(architecture.AMD64) {
		return ""
	}
	return "-" + arch
}
