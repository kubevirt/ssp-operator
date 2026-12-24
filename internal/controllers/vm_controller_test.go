package controllers

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	metrics "kubevirt.io/ssp-operator/pkg/monitoring/metrics/ssp-operator"
)

var _ = BeforeSuite(func() {
	Expect(metrics.SetupMetrics()).To(Succeed())
})

var _ = Describe("VM controller", func() {
	const (
		namespace    = "test-namespace"
		rbdVolume    = "rbd"
		nonRbdVolume = "other"
	)

	newPvcAndPv := func(name, driver string) []client.Object {
		return []client.Object{
			&corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeName: name,
					VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
				},
			},
			&corev1.PersistentVolume{
				// The controller sets a namespace when it gets the PV. A real client ignores it, the fake client does not.
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Spec: corev1.PersistentVolumeSpec{
					PersistentVolumeSource: corev1.PersistentVolumeSource{
						CSI: &corev1.CSIPersistentVolumeSource{Driver: driver},
					},
				},
			},
		}
	}

	rbdMetricValue := func(vmName string) float64 {
		families, err := ctrlmetrics.Registry.Gather()
		Expect(err).ToNot(HaveOccurred())
		for _, family := range families {
			if family.GetName() != "kubevirt_ssp_vm_rbd_block_volume_without_rxbounce" {
				continue
			}
			for _, metric := range family.GetMetric() {
				for _, label := range metric.GetLabel() {
					if label.GetName() == "name" && label.GetValue() == vmName {
						return metric.GetGauge().GetValue()
					}
				}
			}
		}
		Fail("metric not found for VM " + vmName)
		return 0
	}

	DescribeTable("should report an impacted RBD volume of a VM with more volumes", func(vmName string, volumes ...string) {
		objects := append(newPvcAndPv(rbdVolume, "openshift-storage.rbd.csi.ceph.com"), newPvcAndPv(nonRbdVolume, "other.csi.driver")...)
		vm := &kubevirtv1.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Name: vmName, Namespace: namespace},
			Spec:       kubevirtv1.VirtualMachineSpec{Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{}},
		}
		for _, volume := range volumes {
			vm.Spec.Template.Spec.Volumes = append(vm.Spec.Template.Spec.Volumes, kubevirtv1.Volume{
				Name:         volume,
				VolumeSource: kubevirtv1.VolumeSource{DataVolume: &kubevirtv1.DataVolumeSource{Name: volume}},
			})
		}

		controller := &vmController{client: fake.NewClientBuilder().WithObjects(objects...).Build()}
		Expect(controller.setVmVolumesMetrics(context.Background(), vm)).To(Succeed())
		Expect(rbdMetricValue(vmName)).To(Equal(float64(1)))
	},
		Entry("when it is the last volume", "vm-rbd-last", nonRbdVolume, rbdVolume),
		Entry("when it is not the last volume", "vm-rbd-first", rbdVolume, nonRbdVolume),
	)
})
