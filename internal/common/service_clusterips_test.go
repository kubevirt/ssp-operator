package common

import (
	"reflect"
	"testing"

	v1 "k8s.io/api/core/v1"
)

func Test_defaultUpdateFunc_preservesServiceClusterIPs(t *testing.T) {
	expected := &v1.Service{Spec: v1.ServiceSpec{Type: v1.ServiceTypeClusterIP}}
	found := &v1.Service{Spec: v1.ServiceSpec{
		Type:       v1.ServiceTypeClusterIP,
		ClusterIP:  "10.0.0.1",
		ClusterIPs: []string{"10.0.0.1", "fd00::1"},
		IPFamilies: []v1.IPFamily{v1.IPv4Protocol, v1.IPv6Protocol},
		IPFamilyPolicy: func() *v1.IPFamilyPolicy {
			p := v1.IPFamilyPolicyPreferDualStack
			return &p
		}(),
	}}

	defaultUpdateFunc(expected, found)

	if found.Spec.ClusterIP != "10.0.0.1" {
		t.Fatalf("ClusterIP not preserved, got %q", found.Spec.ClusterIP)
	}
	if !reflect.DeepEqual(found.Spec.ClusterIPs, []string{"10.0.0.1", "fd00::1"}) {
		t.Fatalf("ClusterIPs not preserved, got %v", found.Spec.ClusterIPs)
	}
	if !reflect.DeepEqual(found.Spec.IPFamilies, []v1.IPFamily{v1.IPv4Protocol, v1.IPv6Protocol}) {
		t.Fatalf("IPFamilies not preserved, got %v", found.Spec.IPFamilies)
	}
	if found.Spec.IPFamilyPolicy == nil || *found.Spec.IPFamilyPolicy != v1.IPFamilyPolicyPreferDualStack {
		t.Fatalf("IPFamilyPolicy not preserved, got %v", found.Spec.IPFamilyPolicy)
	}
}
