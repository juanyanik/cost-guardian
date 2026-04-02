// api/v1alpha1/workloadpolicy_types.go
//
// Go type definitions for the WorkloadPolicy custom resource.
// These structs are the source of truth — the CRD YAML in manifests/crds/
// is generated from these via `make manifests` (controller-gen).
//
// After changing anything here, run: make generate manifests

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// WorkloadPolicySpec defines the desired state of a WorkloadPolicy.
type WorkloadPolicySpec struct {
	// Selector targets Deployments (and StatefulSets) in the same namespace
	// that this policy governs. All matching workloads are analyzed together.
	// +kubebuilder:validation:Required
	Selector metav1.LabelSelector `json:"selector"`

	// ScheduleScaling configures automatic scale-to-zero outside business hours.
	// +optional
	ScheduleScaling ScheduleScalingSpec `json:"scheduleScaling,omitempty"`

	// Rightsizing controls how the operator handles over-provisioned resources.
	// +optional
	Rightsizing RightsizingSpec `json:"rightsizing,omitempty"`

	// BudgetAlert triggers a Slack notification when projected cost exceeds a threshold.
	// +optional
	BudgetAlert BudgetAlertSpec `json:"budgetAlert,omitempty"`
}

// ScheduleScalingSpec defines when to scale workloads to zero and back up.
type ScheduleScalingSpec struct {
	// Enabled activates schedule-based scaling for matched workloads.
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`

	// ScaleDownCron is a standard 5-field cron expression (minute hour dom month dow)
	// that defines when to scale matched Deployments to 0 replicas.
	// Example: "0 20 * * 1-5" = weekdays at 8pm.
	// +optional
	ScaleDownCron string `json:"scaleDownCron,omitempty"`

	// ScaleUpCron defines when to restore matched Deployments to their previous
	// replica count (saved in an annotation before scale-down).
	// Example: "0 8 * * 1-5" = weekdays at 8am.
	// +optional
	ScaleUpCron string `json:"scaleUpCron,omitempty"`

	// Timezone is an IANA timezone name used to evaluate the cron expressions.
	// Defaults to UTC.
	// +kubebuilder:default="UTC"
	// +optional
	Timezone string `json:"timezone,omitempty"`
}

// RightsizingMode defines how the operator acts on rightsizing findings.
// +kubebuilder:validation:Enum=recommend;enforce
type RightsizingMode string

const (
	// RightsizingModeRecommend writes findings to .status only — no changes made.
	RightsizingModeRecommend RightsizingMode = "recommend"

	// RightsizingModeEnforce patches Deployment resource requests automatically.
	RightsizingModeEnforce RightsizingMode = "enforce"
)

// RightsizingSpec controls resource rightsizing behavior.
type RightsizingSpec struct {
	// Mode controls whether findings are just recorded (recommend) or applied (enforce).
	// +kubebuilder:default=recommend
	// +optional
	Mode RightsizingMode `json:"mode,omitempty"`

	// CPUHeadroomPercent adds this percentage on top of the P95 CPU usage when
	// computing the recommended CPU request. Default: 20.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=200
	// +kubebuilder:default=20
	// +optional
	CPUHeadroomPercent int `json:"cpuHeadroomPercent,omitempty"`

	// MemoryHeadroomPercent adds this percentage on top of P95 memory usage.
	// Memory gets more headroom than CPU because it's incompressible. Default: 30.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=200
	// +kubebuilder:default=30
	// +optional
	MemoryHeadroomPercent int `json:"memoryHeadroomPercent,omitempty"`

	// MinObservationHours is the minimum hours of Metrics Server history required
	// before the operator will act on findings. Default: 48.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=48
	// +optional
	MinObservationHours int `json:"minObservationHours,omitempty"`
}

// BudgetAlertSpec configures cost threshold notifications.
type BudgetAlertSpec struct {
	// MonthlyUSDLimit is the projected monthly cost threshold in USD.
	// When the total cost of matched workloads exceeds this, a Slack alert fires.
	// +optional
	MonthlyUSDLimit float64 `json:"monthlyUSDLimit,omitempty"`

	// SlackChannel overrides the operator's default Slack channel for this policy.
	// +optional
	SlackChannel string `json:"slackChannel,omitempty"`
}

// WorkloadPolicyStatus is written by the operator after each reconcile loop.
// Read it with: kubectl describe workloadpolicy <name>
type WorkloadPolicyStatus struct {
	// LastEvaluationTime is when the operator last evaluated this policy.
	// +optional
	LastEvaluationTime *metav1.Time `json:"lastEvaluationTime,omitempty"`

	// TotalMonthlyCostUSD is the sum of projected monthly costs for all matched workloads.
	// +optional
	TotalMonthlyCostUSD float64 `json:"totalMonthlyCostUSD,omitempty"`

	// TotalWastedCPU is the total CPU waste (requested but unused) across all matched workloads.
	// +optional
	TotalWastedCPU resource.Quantity `json:"totalWastedCPU,omitempty"`

	// TotalWastedMemory is the total memory waste across all matched workloads.
	// +optional
	TotalWastedMemory resource.Quantity `json:"totalWastedMemory,omitempty"`

	// Findings contains per-workload analysis results.
	// +optional
	Findings []WorkloadFinding `json:"findings,omitempty"`

	// Conditions follows the standard Kubernetes condition conventions.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// WorkloadFinding describes the analysis result for a single workload.
type WorkloadFinding struct {
	// WorkloadName is the name of the Deployment or StatefulSet.
	WorkloadName string `json:"workloadName"`

	// WorkloadKind is "Deployment" or "StatefulSet".
	WorkloadKind string `json:"workloadKind"`

	// ActualCPUCores is the P95 CPU usage in fractional cores.
	ActualCPUCores float64 `json:"actualCPUCores"`

	// ActualMemoryGB is the P95 memory usage in GiB.
	ActualMemoryGB float64 `json:"actualMemoryGB"`

	// RequestedCPU is the current sum of CPU requests across all containers.
	RequestedCPU resource.Quantity `json:"requestedCPU"`

	// RequestedMemory is the current sum of memory requests.
	RequestedMemory resource.Quantity `json:"requestedMemory"`

	// WastedCPU is the delta between RequestedCPU and P95 actual usage.
	WastedCPU resource.Quantity `json:"wastedCPU"`

	// WastedMemory is the delta between RequestedMemory and P95 actual usage.
	WastedMemory resource.Quantity `json:"wastedMemory"`

	// RecommendedCPU is the suggested CPU request (P95 + headroom, rounded).
	RecommendedCPU resource.Quantity `json:"recommendedCPU"`

	// RecommendedMemory is the suggested memory request (P95 + headroom, rounded).
	RecommendedMemory resource.Quantity `json:"recommendedMemory"`

	// ProjectedMonthlyCostUSD is the estimated monthly cost for this workload.
	ProjectedMonthlyCostUSD float64 `json:"projectedMonthlyCostUSD"`

	// LastUpdated is when this finding was last computed.
	LastUpdated metav1.Time `json:"lastUpdated"`
}

// Condition type constants used in WorkloadPolicyStatus.Conditions.
const (
	// ConditionReady indicates the policy is actively being evaluated.
	ConditionReady = "Ready"

	// ConditionMetricsAvailable indicates Metrics Server data is available.
	ConditionMetricsAvailable = "MetricsAvailable"

	// ConditionBudgetExceeded indicates the projected cost exceeds the budget limit.
	ConditionBudgetExceeded = "BudgetExceeded"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=wp,categories=cost-guardian
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=".spec.rightsizing.mode"
// +kubebuilder:printcolumn:name="Monthly Cost",type=number,JSONPath=".status.totalMonthlyCostUSD",format=float,priority=0
// +kubebuilder:printcolumn:name="Schedule",type=boolean,JSONPath=".spec.scheduleScaling.enabled"
// +kubebuilder:printcolumn:name="Last Evaluated",type=date,JSONPath=".status.lastEvaluationTime"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// WorkloadPolicy is the Schema for the workloadpolicies API.
// Create one per team or environment to define how Cost Guardian manages costs.
type WorkloadPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkloadPolicySpec   `json:"spec,omitempty"`
	Status WorkloadPolicyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WorkloadPolicyList contains a list of WorkloadPolicy.
type WorkloadPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WorkloadPolicy `json:"items"`
}

func init() {
	SchemeBuilder.Register(&WorkloadPolicy{}, &WorkloadPolicyList{})
}

// ensure corev1 import is used (referenced indirectly via resource.Quantity)
var _ = corev1.Pod{}
