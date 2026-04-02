// internal/analyzer/analyzer.go
//
// The analyzer compares actual pod resource usage (from the Metrics Server)
// against declared resource requests, then produces rightsizing recommendations
// with configurable headroom percentages.
//
// Design notes:
//   - We compute the P95 of actual usage across all pods rather than the average,
//     which prevents us from over-downsizing workloads with occasional spikes.
//   - CPU is treated as compressible (throttling, not OOM), so we're more
//     aggressive with headroom. Memory is incompressible, so we're more conservative.
//   - Recommendations are rounded to the nearest milliCPU / MiB to avoid
//     generating noisy diffs in GitOps workflows.

package analyzer

import (
	"math"
	"sort"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

// Input contains everything the analyzer needs to make a decision.
type Input struct {
	Deployment appsv1.Deployment
	Pods       []corev1.Pod

	// PodMetrics is fetched from the Metrics Server API.
	// Each item contains per-container CPU/memory usage at a point in time.
	PodMetrics []metricsv1beta1.PodMetrics

	// CPUHeadroomPercent is added on top of P95 usage for the CPU recommendation.
	// E.g. 20 means: recommend P95_cpu * 1.20
	CPUHeadroomPercent int

	// MemHeadroomPercent is added on top of P95 usage for memory.
	MemHeadroomPercent int
}

// Result is the output of the analysis for one Deployment.
type Result struct {
	// Actual resource usage — aggregated across all pods.
	ActualCPUCores float64
	ActualMemoryGB float64

	// What Kubernetes currently thinks this workload needs (sum of requests).
	RequestedCPU    resource.Quantity
	RequestedMemory resource.Quantity

	// Delta between requested and actual — the "waste".
	WastedCPU    resource.Quantity
	WastedMemory resource.Quantity

	// What we recommend setting requests to, with headroom applied.
	RecommendedCPU    resource.Quantity
	RecommendedMemory resource.Quantity
}

// Analyze runs the full analysis pipeline for one Deployment.
func Analyze(in Input) Result {
	// ── Step 1: Aggregate CPU and memory across all pod/container metrics ─────
	cpuSamples := collectCPUSamples(in.PodMetrics)
	memSamples := collectMemorySamples(in.PodMetrics)

	// ── Step 2: P95 of actual usage ───────────────────────────────────────────
	// Using P95 rather than mean guards against bursty workloads.
	p95CPU := percentile(cpuSamples, 95) // in millicores
	p95Mem := percentile(memSamples, 95) // in bytes

	// ── Step 3: Sum of declared resource requests ──────────────────────────────
	requestedCPUMillis := int64(0)
	requestedMemBytes := int64(0)
	for _, c := range in.Deployment.Spec.Template.Spec.Containers {
		if req := c.Resources.Requests.Cpu(); req != nil {
			requestedCPUMillis += req.MilliValue()
		}
		if req := c.Resources.Requests.Memory(); req != nil {
			requestedMemBytes += req.Value()
		}
	}

	// ── Step 4: Apply headroom to get recommendation ───────────────────────────
	cpuHeadroom := 1.0 + float64(in.CPUHeadroomPercent)/100.0
	memHeadroom := 1.0 + float64(in.MemHeadroomPercent)/100.0

	recommendedCPUMillis := roundToNearest(p95CPU*cpuHeadroom, 10)   // round to 10m
	recommendedMemBytes := roundToNearest(p95Mem*memHeadroom, 1<<20) // round to 1 MiB

	// ── Step 5: Calculate waste (clamped to zero — we never report negative waste)
	wastedCPUMillis := math.Max(0, float64(requestedCPUMillis)-p95CPU)
	wastedMemBytes := math.Max(0, float64(requestedMemBytes)-p95Mem)

	// ── Step 6: Build resource.Quantity values ────────────────────────────────
	recommendedCPU := *resource.NewMilliQuantity(int64(recommendedCPUMillis), resource.DecimalSI)
	recommendedMem := *resource.NewQuantity(int64(recommendedMemBytes), resource.BinarySI)
	wastedCPU := *resource.NewMilliQuantity(int64(wastedCPUMillis), resource.DecimalSI)
	wastedMem := *resource.NewQuantity(int64(wastedMemBytes), resource.BinarySI)
	requestedCPUQ := *resource.NewMilliQuantity(requestedCPUMillis, resource.DecimalSI)
	requestedMemQ := *resource.NewQuantity(requestedMemBytes, resource.BinarySI)

	return Result{
		ActualCPUCores: p95CPU / 1000.0,                  // convert millicores → cores
		ActualMemoryGB: p95Mem / (1024 * 1024 * 1024),    // bytes → GiB
		RequestedCPU:   requestedCPUQ,
		RequestedMemory: requestedMemQ,
		WastedCPU:      wastedCPU,
		WastedMemory:   wastedMem,
		RecommendedCPU:    recommendedCPU,
		RecommendedMemory: recommendedMem,
	}
}

// collectCPUSamples aggregates CPU usage (in millicores) from all pod metrics.
// Each pod contributes the sum of its container usages.
func collectCPUSamples(podMetrics []metricsv1beta1.PodMetrics) []float64 {
	var samples []float64
	for _, pm := range podMetrics {
		total := int64(0)
		for _, c := range pm.Containers {
			if cpu := c.Usage.Cpu(); cpu != nil {
				total += cpu.MilliValue()
			}
		}
		samples = append(samples, float64(total))
	}
	return samples
}

// collectMemorySamples aggregates memory usage (in bytes) from all pod metrics.
func collectMemorySamples(podMetrics []metricsv1beta1.PodMetrics) []float64 {
	var samples []float64
	for _, pm := range podMetrics {
		total := int64(0)
		for _, c := range pm.Containers {
			if mem := c.Usage.Memory(); mem != nil {
				total += mem.Value()
			}
		}
		samples = append(samples, float64(total))
	}
	return samples
}

// percentile returns the Nth percentile of a float64 slice.
// Returns 0 if the slice is empty.
func percentile(data []float64, p float64) float64 {
	if len(data) == 0 {
		return 0
	}
	sorted := make([]float64, len(data))
	copy(sorted, data)
	sort.Float64s(sorted)

	// Nearest-rank method — simple and suitable for small sample sets.
	rank := math.Ceil(p/100.0*float64(len(sorted))) - 1
	idx := int(math.Max(0, math.Min(rank, float64(len(sorted)-1))))
	return sorted[idx]
}

// roundToNearest rounds x to the nearest multiple of base.
// Used to avoid noisy 1m CPU / 1-byte memory diffs.
func roundToNearest(x, base float64) float64 {
	if base == 0 {
		return x
	}
	return math.Round(x/base) * base
}
