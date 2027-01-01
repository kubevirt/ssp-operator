package controllers

import (
	"context"
	"reflect"
	"testing"

	"github.com/go-logr/logr"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"kubevirt.io/ssp-operator/internal/common"
)

func Test_serviceReconciler_preservesServiceClusterIPs(t *testing.T) {
	const namespace = "kubevirt"

	deployment := &apps.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name:      OperatorName,
		Namespace: namespace,
		UID:       types.UID("deployment-uid"),
	}}
	found := ServiceObject(namespace, "")
	found.Spec.ClusterIP = "10.0.0.1"
	found.Spec.ClusterIPs = []string{"10.0.0.1", "fd00::1"}
	found.Spec.IPFamilies = []v1.IPFamily{v1.IPv4Protocol, v1.IPv6Protocol}
	policy := v1.IPFamilyPolicyPreferDualStack
	found.Spec.IPFamilyPolicy = &policy

	apiClient := fake.NewClientBuilder().WithScheme(common.Scheme).WithObjects(deployment, found).Build()
	reconciler := &serviceReconciler{
		log:               logr.Discard(),
		operatorNamespace: namespace,
		client:            apiClient,
		deployment:        deployment,
	}

	key := types.NamespacedName{Namespace: namespace, Name: common.SspOperatorMetricsServiceName}
	if _, err := reconciler.Reconcile(context.Background(), reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	updated := &v1.Service{}
	if err := apiClient.Get(context.Background(), key, updated); err != nil {
		t.Fatalf("get service: %v", err)
	}

	if updated.Spec.ClusterIP != "10.0.0.1" {
		t.Errorf("ClusterIP not preserved, got %q", updated.Spec.ClusterIP)
	}
	if !reflect.DeepEqual(updated.Spec.ClusterIPs, []string{"10.0.0.1", "fd00::1"}) {
		t.Errorf("ClusterIPs not preserved, got %v", updated.Spec.ClusterIPs)
	}
	if !reflect.DeepEqual(updated.Spec.IPFamilies, []v1.IPFamily{v1.IPv4Protocol, v1.IPv6Protocol}) {
		t.Errorf("IPFamilies not preserved, got %v", updated.Spec.IPFamilies)
	}
	if updated.Spec.IPFamilyPolicy == nil || *updated.Spec.IPFamilyPolicy != v1.IPFamilyPolicyPreferDualStack {
		t.Errorf("IPFamilyPolicy not preserved, got %v", updated.Spec.IPFamilyPolicy)
	}
}
