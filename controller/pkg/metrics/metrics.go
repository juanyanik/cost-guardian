// pkg/metrics/metrics.go
//
// Registers all custom Prometheus metrics exposed by Cost Guardian.
// Imported by the controller to record observations; scraped by Prometheus
// and visualised in the bundled Grafana dashboard.
//
// Metric naming follows the Prometheus best-practices convention:
//   <namespace>_<subsystem>_<name>_<unit>

package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

var (
	// WorkloadMonthlyCost tracks the estimated monthly USD cost per workload.
	// Labels: namespace, deployment
	WorkloadMonthlyCost = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "costguardian",
			Subsystem: "workload",
			Name:      "monthly_cost_usd",
			Help:      "Estimated monthly cost in USD for a workload based on actual resource usage.",
		},
		[]string{"namespace", "deployment"},
	)

	// WorkloadWasteCPU tracks idle CPU (requested but not used) per workload.
	// Value is in fractional CPU cores.
	WorkloadWasteCPU = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "costguardian",
			Subsystem: "workload",
			Name:      "waste_cpu_cores",
			Help:      "CPU cores requested but not actually used (P95 usage vs requests).",
		},
		[]string{"namespace", "deployment"},
	)

	// WorkloadWasteMemory tracks idle memory per workload, in bytes.
	WorkloadWasteMemory = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "costguardian",
			Subsystem: "workload",
			Name:      "waste_memory_bytes",
			Help:      "Memory bytes requested but not actually used (P95 usage vs requests).",
		},
		[]string{"namespace", "deployment"},
	)

	// ClusterTotalWaste is the sum of all workload monthly costs that are
	// identified as wasted — the headline number for the Grafana overview panel.
	ClusterTotalWaste = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "costguardian",
			Subsystem: "cluster",
			Name:      "total_waste_usd",
			Help:      "Total estimated monthly USD waste across all monitored workloads.",
		},
	)

	// PoliciesEnforcedTotal counts how many times the operator has patched
	// a workload's resource requests (enforce mode only).
	PoliciesEnforcedTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: "costguardian",
			Name:      "policies_enforced_total",
			Help:      "Cumulative number of rightsizing patches applied to workloads.",
		},
	)

	// ScaleDownsTotal counts how many schedule-based scale-to-zero operations
	// have been performed since the operator started.
	ScaleDownsTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: "costguardian",
			Name:      "scaledowns_total",
			Help:      "Cumulative number of schedule-based scale-to-zero operations.",
		},
	)

	// ReconcileDuration measures how long each reconcile loop takes, so we can
	// alert if the operator is falling behind.
	ReconcileDuration = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: "costguardian",
			Name:      "reconcile_duration_seconds",
			Help:      "Time taken to complete a single WorkloadPolicy reconcile loop.",
			// Buckets tuned for an expected p99 of ~2s on a 100-node cluster.
			Buckets: prometheus.ExponentialBuckets(0.01, 2, 10),
		},
	)
)

func init() {
	// Register all metrics with the controller-runtime metrics registry,
	// which exposes them on the /metrics HTTP endpoint managed by the manager.
	metrics.Registry.MustRegister(
		WorkloadMonthlyCost,
		WorkloadWasteCPU,
		WorkloadWasteMemory,
		ClusterTotalWaste,
		PoliciesEnforcedTotal,
		ScaleDownsTotal,
		ReconcileDuration,
	)
}
