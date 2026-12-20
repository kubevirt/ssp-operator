package controllers

import (
	"context"
	"fmt"
	"slices"
	"strings"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	crd_watch "kubevirt.io/ssp-operator/internal/crd-watch"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	ssp "kubevirt.io/ssp-operator/api/v1beta3"
)

const (
	OlmNameLabel = "olm.webhook-description-generate-name"

	// OLM sets the label value to the webhook description's generateName from the CSV,
	// which is versioned, for example "validation.v1beta3.ssp.kubevirt.io".
	// Match the value with a prefix and suffix, so that all API versions are covered.
	OlmNameLabelValuePrefix = "validation."
	OlmNameLabelValueSuffix = ".ssp.kubevirt.io"
)

// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingwebhookconfigurations,verbs=get;update

// NewWebhookConfigurationController creates a controller
// that watches ValidatingWebhookConfiguration created by OLM,
// and removes any namespaceSelector defined in it.
//
// The OLM limits the webhook scope to the namespaces that are defined in the OperatorGroup
// by setting namespaceSelector in the ValidatingWebhookConfiguration.
// We would like our webhook to intercept requests from all namespaces.
//
// The SSP operator already watches all ValidatingWebhookConfigurations, because
// of template validator operand, so this controller is not a performance issue.
func NewWebhookConfigurationController() Controller {
	return &webhookCtrl{}
}

type webhookCtrl struct {
	apiClient client.Client
}

var _ Controller = &webhookCtrl{}

var _ reconcile.Reconciler = &webhookCtrl{}

func (w *webhookCtrl) Name() string {
	return "validating-webhook-controller"
}

func (w *webhookCtrl) AddToManager(mgr ctrl.Manager, _ crd_watch.CrdList) error {
	w.apiClient = mgr.GetClient()

	// Remove the namespaceSelector from the webhook configurations that already
	// exist, so that the webhook is called for SSP CRs created in all namespaces
	// as soon as the operator starts. Otherwise, the selector would be removed
	// only when the webhook configuration is updated after the operator started,
	// and SSP CRs created in the meantime would bypass the validation.
	if err := w.removeNamespaceSelectors(context.Background(), mgr.GetAPIReader()); err != nil {
		return fmt.Errorf("failed to remove namespaceSelector from existing webhook configurations: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		Named(w.Name()).
		For(&admissionv1.ValidatingWebhookConfiguration{}, builder.WithPredicates(
			predicate.NewPredicateFuncs(hasExpectedLabel),
		)).
		Complete(w)
}

// removeNamespaceSelectors removes the namespaceSelector from all
// existing SSP webhook configurations that have the OLM label.
func (w *webhookCtrl) removeNamespaceSelectors(ctx context.Context, reader client.Reader) error {
	configs := &admissionv1.ValidatingWebhookConfigurationList{}
	if err := reader.List(ctx, configs); err != nil {
		return err
	}

	for i := range configs.Items {
		webhookConfig := &configs.Items[i]
		if !hasExpectedLabel(webhookConfig) {
			continue
		}
		if !updateWebhookConfiguration(webhookConfig) {
			continue
		}
		if err := w.apiClient.Update(ctx, webhookConfig); err != nil {
			return err
		}
	}

	return nil
}

func (w *webhookCtrl) RequiredCrds() []string {
	return nil
}

func (w *webhookCtrl) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	webhookConfig := &admissionv1.ValidatingWebhookConfiguration{}
	if err := w.apiClient.Get(ctx, request.NamespacedName, webhookConfig); err != nil {
		if errors.IsNotFound(err) {
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, err
	}

	if !hasExpectedLabel(webhookConfig) {
		return reconcile.Result{}, nil
	}

	if changed := updateWebhookConfiguration(webhookConfig); !changed {
		return reconcile.Result{}, nil
	}

	err := w.apiClient.Update(ctx, webhookConfig)
	return reconcile.Result{}, err
}

func hasExpectedLabel(obj client.Object) bool {
	value, exists := obj.GetLabels()[OlmNameLabel]
	return exists &&
		strings.HasPrefix(value, OlmNameLabelValuePrefix) &&
		strings.HasSuffix(value, OlmNameLabelValueSuffix)
}

func updateWebhookConfiguration(webhookConfig *admissionv1.ValidatingWebhookConfiguration) bool {
	var changed bool
	for i := range webhookConfig.Webhooks {
		webhook := &webhookConfig.Webhooks[i]
		if webhook.NamespaceSelector == nil {
			continue
		}
		// Check if the webhook reacts to SSP resource.
		var hasSspRule bool
		for _, rule := range webhook.Rules {
			if slices.Contains(rule.APIGroups, ssp.GroupVersion.Group) {
				hasSspRule = true
				break
			}
		}
		if !hasSspRule {
			continue
		}

		webhook.NamespaceSelector = nil
		changed = true
	}
	return changed
}
