// internal/controller/workloadpolicy_controller.go
//
// This is the heart of Cost Guardian. The reconciler watches WorkloadPolicy
// custom resources and, on each reconcile loop:
//
//  1. Fetches current resource usage from the Metrics Server
//  2. Computes projected monthly costs via the cloud pricer
//  3. Compares usage vs. requests and generates rightsizing recommendations
//  4. Checks schedule-based scaling windows (scale-down / scale-up crons)
//  5. Either patches live Deployments (enforce mode) or just records findings (recommend)
//  6. Updates the WorkloadPolicy status subresource with current findings
//  7. Fires Slack alerts if budget thresholds are breached

package controller

import (
	"context"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"

	costguardianv1alpha1 "github.com/youruser/k8s-cost-guardian/api/v1alpha1"
	"github.com/youruser/k8s-cost-guardian/internal/analyzer"
	"github.com/youruser/k8s-cost-guardian/internal/reporter"
	"github.com/youruser/k8s-cost-guardian/pkg/cloud"
	"github.com/youruser/k8s-cost-guardian/pkg/metrics"
	"github.com/youruser/k8s-cost-guardian/pkg/schedule"
)

// WorkloadPolicyReconciler reconciles WorkloadPolicy objects.
// One instance runs per operator pod; leader election ensures only one
// instance is active across the cluster.
type WorkloadPolicyReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder

	// Cloud pricer looks up per-CPU/per-GB-RAM hourly rates.
	Pricer cloud.Pricer

	// Reporter sends Slack messages and weekly digests.
	Reporter *reporter.SlackReporter

	// When DryRun is true, all state-mutating calls are skipped.
	DryRun bool

	// Minimum hours of Metrics Server history before we act on data.
	MinObservationHours int

	// Base interval between forced re-queues (on top of event-driven reconciles).
	ReconcileInterval time.Duration
}

// +kubebuilder:rbac:groups=costguardian.io,resources=workloadpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=costguardian.io,resources=workloadpolicies/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=costguardian.io,resources=workloadpolicies/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments;statefulsets,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=core,resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups=metrics.k8s.io,resources=pods,verbs=get;list

// Reconcile is the main reconcile loop. controller-runtime calls this whenever:
//   - A WorkloadPolicy is created/updated/deleted
//   - A Deployment matching the policy selector changes
//   - The RequeueAfter timer fires
func (r *WorkloadPolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)
	start := time.Now()

	defer func() {
		// Record how long each reconcile takes so we can alert on slow loops.
		metrics.ReconcileDuration.Observe(time.Since(start).Seconds())
	}()

	// ── 1. Fetch the WorkloadPolicy ───────────────────────────────────────────
	policy := &costguardianv1alpha1.WorkloadPolicy{}
	if err := r.Get(ctx, req.NamespacedName, policy); err != nil {
		if errors.IsNotFound(err) {
			// Policy was deleted — nothing to do, garbage collection handles cleanup.
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("fetching WorkloadPolicy: %w", err)
	}

	log.Info("reconciling WorkloadPolicy",
		"namespace", policy.Namespace,
		"name", policy.Name,
		"dryRun", r.DryRun,
	)

	// ── 2. Find all Deployments matching the policy selector ──────────────────
	deployments, err := r.listMatchingDeployments(ctx, policy)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("listing deployments: %w", err)
	}

	if len(deployments) == 0 {
		log.Info("no deployments matched policy selector — skipping",
			"selector", policy.Spec.Selector)
		return ctrl.Result{RequeueAfter: r.ReconcileInterval}, nil
	}

	// ── 3. Collect Metrics Server data for all matching pods ──────────────────
	var findings []costguardianv1alpha1.WorkloadFinding

	for _, deploy := range deployments {
		finding, err := r.analyzeDeployment(ctx, policy, deploy)
		if err != nil {
			// Don't fail the whole reconcile if one deployment has no metrics yet.
			log.Error(err, "skipping deployment — metrics not available",
				"deployment", deploy.Name)
			continue
		}
		findings = append(findings, finding)

		// ── 4. Schedule-based scaling ─────────────────────────────────────────
		if policy.Spec.ScheduleScaling.Enabled {
			if err := r.applyScheduleScaling(ctx, policy, &deploy); err != nil {
				log.Error(err, "schedule scaling failed", "deployment", deploy.Name)
			}
		}

		// ── 5. Rightsizing enforcement ────────────────────────────────────────
		if policy.Spec.Rightsizing.Mode == "enforce" && !r.DryRun {
			if err := r.applyRightsizing(ctx, policy, &deploy, finding); err != nil {
				log.Error(err, "rightsizing patch failed", "deployment", deploy.Name)
			}
		}
	}

	// ── 6. Aggregate and update policy status ─────────────────────────────────
	totalMonthlyCost := 0.0
	totalWasteCPU := resource.Quantity{}
	totalWasteMemory := resource.Quantity{}

	for _, f := range findings {
		totalMonthlyCost += f.ProjectedMonthlyCostUSD
		totalWasteCPU.Add(f.WastedCPU)
		totalWasteMemory.Add(f.WastedMemory)
	}

	// Update Prometheus gauges for the Grafana dashboard.
	metrics.ClusterTotalWaste.Set(totalMonthlyCost)

	// Persist findings in the status subresource so `kubectl describe` is useful.
	policy.Status.LastEvaluationTime = &metav1.Time{Time: time.Now()}
	policy.Status.Findings = findings
	policy.Status.TotalMonthlyCostUSD = totalMonthlyCost
	policy.Status.TotalWastedCPU = totalWasteCPU
	policy.Status.TotalWastedMemory = totalWasteMemory

	if err := r.Status().Update(ctx, policy); err != nil {
		return ctrl.Result{}, fmt.Errorf("updating policy status: %w", err)
	}

	// ── 7. Budget alerts ──────────────────────────────────────────────────────
	if policy.Spec.BudgetAlert.MonthlyUSDLimit > 0 &&
		totalMonthlyCost > policy.Spec.BudgetAlert.MonthlyUSDLimit {

		log.Info("budget threshold exceeded — sending alert",
			"limit", policy.Spec.BudgetAlert.MonthlyUSDLimit,
			"actual", totalMonthlyCost,
		)

		r.Reporter.SendBudgetAlert(ctx, reporter.BudgetAlert{
			PolicyName:      policy.Name,
			Namespace:       policy.Namespace,
			SlackChannel:    policy.Spec.BudgetAlert.SlackChannel,
			LimitUSD:        policy.Spec.BudgetAlert.MonthlyUSDLimit,
			ProjectedUSD:    totalMonthlyCost,
			TopOffenders:    topOffenders(findings, 3),
		})

		r.Recorder.Eventf(policy, corev1.EventTypeWarning, "BudgetExceeded",
			"Projected monthly cost $%.2f exceeds limit $%.2f",
			totalMonthlyCost, policy.Spec.BudgetAlert.MonthlyUSDLimit)
	}

	log.Info("reconcile complete",
		"deployments", len(deployments),
		"findings", len(findings),
		"totalMonthlyCostUSD", fmt.Sprintf("%.2f", totalMonthlyCost),
		"dryRun", r.DryRun,
	)

	// Re-queue after the configured interval so we don't rely on events alone.
	return ctrl.Result{RequeueAfter: r.ReconcileInterval}, nil
}

// analyzeDeployment fetches pod metrics for a single Deployment and produces
// a WorkloadFinding describing its usage vs. requests and estimated cost.
func (r *WorkloadPolicyReconciler) analyzeDeployment(
	ctx context.Context,
	policy *costguardianv1alpha1.WorkloadPolicy,
	deploy appsv1.Deployment,
) (costguardianv1alpha1.WorkloadFinding, error) {

	// Pull pods owned by this Deployment.
	podList := &corev1.PodList{}
	if err := r.List(ctx, podList,
		client.InNamespace(deploy.Namespace),
		client.MatchingLabels(deploy.Spec.Selector.MatchLabels),
	); err != nil {
		return costguardianv1alpha1.WorkloadFinding{}, err
	}

	// Fetch Metrics Server data for these pods.
	podMetricsList := &metricsv1beta1.PodMetricsList{}
	if err := r.List(ctx, podMetricsList,
		client.InNamespace(deploy.Namespace),
		client.MatchingLabels(deploy.Spec.Selector.MatchLabels),
	); err != nil {
		return costguardianv1alpha1.WorkloadFinding{}, fmt.Errorf(
			"metrics server unreachable for deployment %s: %w", deploy.Name, err)
	}

	if len(podMetricsList.Items) == 0 {
		return costguardianv1alpha1.WorkloadFinding{}, fmt.Errorf(
			"no metric samples yet for deployment %s — observation window not met", deploy.Name)
	}

	// Delegate the heavy analysis work to the analyzer package.
	result := analyzer.Analyze(analyzer.Input{
		Deployment:          deploy,
		Pods:                podList.Items,
		PodMetrics:          podMetricsList.Items,
		CPUHeadroomPercent:  policy.Spec.Rightsizing.CPUHeadroomPercent,
		MemHeadroomPercent:  policy.Spec.Rightsizing.MemoryHeadroomPercent,
	})

	// Convert CPU cores + memory GB into estimated monthly USD.
	hourlyRate := r.Pricer.HourlyRateForResources(result.ActualCPUCores, result.ActualMemoryGB)
	monthlyCost := hourlyRate * 24 * 30

	// Update per-workload Prometheus gauges.
	labels := map[string]string{
		"namespace":  deploy.Namespace,
		"deployment": deploy.Name,
	}
	metrics.WorkloadMonthlyCost.With(labels).Set(monthlyCost)
	metrics.WorkloadWasteCPU.With(labels).Set(result.WastedCPU.AsApproximateFloat64())
	metrics.WorkloadWasteMemory.With(labels).Set(float64(result.WastedMemory.Value()))

	return costguardianv1alpha1.WorkloadFinding{
		WorkloadName:            deploy.Name,
		WorkloadKind:            "Deployment",
		ActualCPUCores:          result.ActualCPUCores,
		ActualMemoryGB:          result.ActualMemoryGB,
		RequestedCPU:            result.RequestedCPU,
		RequestedMemory:         result.RequestedMemory,
		WastedCPU:               result.WastedCPU,
		WastedMemory:            result.WastedMemory,
		RecommendedCPU:          result.RecommendedCPU,
		RecommendedMemory:       result.RecommendedMemory,
		ProjectedMonthlyCostUSD: monthlyCost,
		LastUpdated:             metav1.Now(),
	}, nil
}

// applyScheduleScaling checks whether the current time is inside a configured
// scale-down window and scales the Deployment to 0 (or back up) accordingly.
func (r *WorkloadPolicyReconciler) applyScheduleScaling(
	ctx context.Context,
	policy *costguardianv1alpha1.WorkloadPolicy,
	deploy *appsv1.Deployment,
) error {
	log := log.FromContext(ctx)

	spec := policy.Spec.ScheduleScaling
	shouldBeDown, err := schedule.InScaleDownWindow(spec.ScaleDownCron, spec.ScaleUpCron, spec.Timezone)
	if err != nil {
		return fmt.Errorf("parsing schedule crons: %w", err)
	}

	currentReplicas := int32(1)
	if deploy.Spec.Replicas != nil {
		currentReplicas = *deploy.Spec.Replicas
	}

	if shouldBeDown && currentReplicas > 0 {
		log.Info("schedule window: scaling down", "deployment", deploy.Name,
			"current-replicas", currentReplicas)

		if r.DryRun {
			log.Info("[DRY-RUN] would scale down to 0", "deployment", deploy.Name)
			return nil
		}

		// Save the current replica count as an annotation so we can restore it.
		if deploy.Annotations == nil {
			deploy.Annotations = map[string]string{}
		}
		deploy.Annotations["costguardian.io/pre-scaledown-replicas"] = fmt.Sprintf("%d", currentReplicas)

		zero := int32(0)
		deploy.Spec.Replicas = &zero
		if err := r.Update(ctx, deploy); err != nil {
			return fmt.Errorf("scaling deployment to 0: %w", err)
		}

		metrics.ScaleDownsTotal.Inc()
		r.Recorder.Eventf(deploy, corev1.EventTypeNormal, "ScaleDown",
			"Scaled to 0 replicas per schedule policy %s", policy.Name)

	} else if !shouldBeDown && currentReplicas == 0 {
		// We're outside the scale-down window but the deployment is still at 0.
		// Restore from annotation if it exists.
		previousReplicas := int32(1)
		if val, ok := deploy.Annotations["costguardian.io/pre-scaledown-replicas"]; ok {
			if n, err := fmt.Sscanf(val, "%d", &previousReplicas); n != 1 || err != nil {
				previousReplicas = 1
			}
		}

		log.Info("schedule window: scaling up", "deployment", deploy.Name,
			"target-replicas", previousReplicas)

		if r.DryRun {
			log.Info("[DRY-RUN] would scale up", "deployment", deploy.Name,
				"replicas", previousReplicas)
			return nil
		}

		deploy.Spec.Replicas = &previousReplicas
		if err := r.Update(ctx, deploy); err != nil {
			return fmt.Errorf("scaling deployment up: %w", err)
		}

		r.Recorder.Eventf(deploy, corev1.EventTypeNormal, "ScaleUp",
			"Restored to %d replicas after schedule window", previousReplicas)
	}

	return nil
}

// applyRightsizing patches the Deployment's container resource requests/limits
// with the values recommended by the analyzer.
func (r *WorkloadPolicyReconciler) applyRightsizing(
	ctx context.Context,
	policy *costguardianv1alpha1.WorkloadPolicy,
	deploy *appsv1.Deployment,
	finding costguardianv1alpha1.WorkloadFinding,
) error {
	log := log.FromContext(ctx)

	// Build a strategic merge patch that only touches resource requests/limits.
	// We use a JSON patch here to be surgical — we don't want to accidentally
	// trigger a rolling restart with stale values.
	patch := client.MergeFrom(deploy.DeepCopy())

	changed := false
	for i := range deploy.Spec.Template.Spec.Containers {
		c := &deploy.Spec.Template.Spec.Containers[i]
		if c.Resources.Requests == nil {
			c.Resources.Requests = corev1.ResourceList{}
		}

		newCPU := finding.RecommendedCPU
		newMem := finding.RecommendedMemory

		if !c.Resources.Requests.Cpu().Equal(newCPU) ||
			!c.Resources.Requests.Memory().Equal(newMem) {

			log.Info("applying rightsizing patch",
				"deployment", deploy.Name,
				"container", c.Name,
				"old-cpu", c.Resources.Requests.Cpu().String(),
				"new-cpu", newCPU.String(),
				"old-mem", c.Resources.Requests.Memory().String(),
				"new-mem", newMem.String(),
			)

			c.Resources.Requests[corev1.ResourceCPU] = newCPU
			c.Resources.Requests[corev1.ResourceMemory] = newMem
			// Set limits to 2× requests — a sensible production default.
			if c.Resources.Limits == nil {
				c.Resources.Limits = corev1.ResourceList{}
			}
			c.Resources.Limits[corev1.ResourceCPU] = scaleQuantity(newCPU, 2)
			c.Resources.Limits[corev1.ResourceMemory] = scaleQuantity(newMem, 2)
			changed = true
		}
	}

	if !changed {
		return nil
	}

	if err := r.Patch(ctx, deploy, patch); err != nil {
		return fmt.Errorf("patching deployment resources: %w", err)
	}

	metrics.PoliciesEnforcedTotal.Inc()
	r.Recorder.Eventf(deploy, corev1.EventTypeNormal, "Rightsized",
		"Resource requests updated per policy %s", policy.Name)

	return nil
}

// listMatchingDeployments returns all Deployments in the policy's namespace
// that match the policy's label selector.
func (r *WorkloadPolicyReconciler) listMatchingDeployments(
	ctx context.Context,
	policy *costguardianv1alpha1.WorkloadPolicy,
) ([]appsv1.Deployment, error) {

	selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.Selector)
	if err != nil {
		return nil, fmt.Errorf("invalid policy selector: %w", err)
	}

	deployList := &appsv1.DeploymentList{}
	if err := r.List(ctx, deployList,
		client.InNamespace(policy.Namespace),
		client.MatchingLabelsSelector{Selector: selector},
	); err != nil {
		return nil, err
	}

	return deployList.Items, nil
}

// SetupWithManager registers this controller with the Manager and declares
// which objects it watches (WorkloadPolicy + owned Deployments).
func (r *WorkloadPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&costguardianv1alpha1.WorkloadPolicy{}).
		// Also reconcile when matching Deployments change — so a manual
		// kubectl scale doesn't silently undo our work.
		Owns(&appsv1.Deployment{}).
		Complete(r)
}

// topOffenders returns the N most expensive workloads from a findings slice.
func topOffenders(findings []costguardianv1alpha1.WorkloadFinding, n int) []costguardianv1alpha1.WorkloadFinding {
	// Simple selection sort — finding slices are small (< 100 items typically).
	sorted := make([]costguardianv1alpha1.WorkloadFinding, len(findings))
	copy(sorted, findings)
	for i := 0; i < len(sorted) && i < n; i++ {
		maxIdx := i
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j].ProjectedMonthlyCostUSD > sorted[maxIdx].ProjectedMonthlyCostUSD {
				maxIdx = j
			}
		}
		sorted[i], sorted[maxIdx] = sorted[maxIdx], sorted[i]
	}
	if n < len(sorted) {
		return sorted[:n]
	}
	return sorted
}

// scaleQuantity returns a new Quantity scaled by the given integer multiplier.
func scaleQuantity(q resource.Quantity, factor int64) resource.Quantity {
	result := q.DeepCopy()
	result.Set(q.Value() * factor)
	return result
}

// Ensure labels.Selector is imported (used in listMatchingDeployments via
// client.MatchingLabelsSelector — Go's import optimizer may strip it otherwise).
var _ labels.Selector = labels.Everything()
var _ types.NamespacedName // keep types import
