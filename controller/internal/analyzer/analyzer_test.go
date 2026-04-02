// internal/analyzer/analyzer_test.go
//
// Unit tests for the resource analyzer.
// These run without a live cluster — all Metrics Server data is mocked.

package analyzer

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

// makeDeployment creates a minimal Deployment with the given CPU/memory requests.
func makeDeployment(cpuRequest, memRequest string) appsv1.Deployment {
	return appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-deploy",
			Namespace: "default",
		},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name:  "app",
							Image: "nginx:alpine",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse(cpuRequest),
									corev1.ResourceMemory: resource.MustParse(memRequest),
								},
							},
						},
					},
				},
			},
		},
	}
}

// makePodMetrics creates a fake PodMetrics entry with a single container.
func makePodMetrics(name, cpuUsage, memUsage string) metricsv1beta1.PodMetrics {
	return metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: "app",
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse(cpuUsage),
					corev1.ResourceMemory: resource.MustParse(memUsage),
				},
			},
		},
	}
}

func TestAnalyze_OverProvisioned(t *testing.T) {
	// Deployment requests 2 CPU and 2Gi memory.
	// Actual usage (from 3 pods) is around 200m CPU and 200Mi memory.
	// We expect the analyzer to recommend significantly lower values.

	input := Input{
		Deployment: makeDeployment("2000m", "2Gi"),
		PodMetrics: []metricsv1beta1.PodMetrics{
			makePodMetrics("pod-1", "180m", "190Mi"),
			makePodMetrics("pod-2", "200m", "210Mi"),
			makePodMetrics("pod-3", "195m", "200Mi"),
		},
		CPUHeadroomPercent: 20,
		MemHeadroomPercent: 30,
	}

	result := Analyze(input)

	// Wasted CPU should be positive (we're using much less than requested).
	if result.WastedCPU.MilliValue() <= 0 {
		t.Errorf("expected positive wasted CPU, got %s", result.WastedCPU.String())
	}

	// Recommended CPU should be substantially less than the 2000m request.
	if result.RecommendedCPU.MilliValue() >= 2000 {
		t.Errorf("expected recommendation < 2000m, got %s", result.RecommendedCPU.String())
	}

	// Headroom should be applied: recommendation > P95 usage (200m).
	// With 20% headroom: 200m * 1.20 = 240m.
	if result.RecommendedCPU.MilliValue() < 200 {
		t.Errorf("expected recommendation > 200m (P95 usage), got %s", result.RecommendedCPU.String())
	}

	t.Logf("Wasted CPU: %s, Recommended CPU: %s", result.WastedCPU.String(), result.RecommendedCPU.String())
	t.Logf("Wasted Mem: %s, Recommended Mem: %s", result.WastedMemory.String(), result.RecommendedMemory.String())
}

func TestAnalyze_NearlyFullyUtilized(t *testing.T) {
	// Deployment requests 500m CPU. Actual usage is 480m.
	// Waste should be near zero; recommendation should not drastically reduce requests.

	input := Input{
		Deployment: makeDeployment("500m", "512Mi"),
		PodMetrics: []metricsv1beta1.PodMetrics{
			makePodMetrics("pod-1", "470m", "490Mi"),
			makePodMetrics("pod-2", "480m", "500Mi"),
			makePodMetrics("pod-3", "475m", "495Mi"),
		},
		CPUHeadroomPercent: 20,
		MemHeadroomPercent: 30,
	}

	result := Analyze(input)

	// Waste should be very small (< 50m).
	if result.WastedCPU.MilliValue() > 50 {
		t.Errorf("expected minimal waste for well-utilized workload, got %s", result.WastedCPU.String())
	}
}

func TestAnalyze_EmptyMetrics(t *testing.T) {
	// No pod metrics available — analyzer should return zero values gracefully.
	input := Input{
		Deployment:         makeDeployment("1", "1Gi"),
		PodMetrics:         []metricsv1beta1.PodMetrics{},
		CPUHeadroomPercent: 20,
		MemHeadroomPercent: 30,
	}

	result := Analyze(input)

	// When there are no metrics, actual usage is 0 — everything is "waste".
	// RecommendedCPU should be 0 (or very small after rounding).
	if result.ActualCPUCores != 0 {
		t.Errorf("expected 0 actual CPU cores with no metrics, got %f", result.ActualCPUCores)
	}
}

func TestAnalyze_P95Calculation(t *testing.T) {
	// Test that P95 ignores extreme outlier spikes.
	// 9 pods at ~100m, 1 pod with a 900m spike.
	// P95 should be around 100m (the spike at P100 should not dominate).

	var metrics []metricsv1beta1.PodMetrics
	for i := 0; i < 9; i++ {
		metrics = append(metrics, makePodMetrics("pod-normal", "100m", "100Mi"))
	}
	// Add one high-usage pod to simulate a brief spike.
	metrics = append(metrics, makePodMetrics("pod-spike", "900m", "900Mi"))

	input := Input{
		Deployment:         makeDeployment("2000m", "2Gi"),
		PodMetrics:         metrics,
		CPUHeadroomPercent: 20,
		MemHeadroomPercent: 30,
	}

	result := Analyze(input)

	// P95 of [100m x9, 900m x1] = 100m (index 9 out of 10 = P90, P95 = 900m).
	// Actually with 10 samples P95 = ceil(0.95 * 10) - 1 = index 8 = 100m.
	// Recommendation = 100m * 1.20 = 120m (rounded to nearest 10m).
	if result.RecommendedCPU.MilliValue() > 200 {
		t.Errorf("P95 should dampen spike — expected recommendation ≤ 200m, got %s",
			result.RecommendedCPU.String())
	}
}

func TestPercentile(t *testing.T) {
	tests := []struct {
		name     string
		data     []float64
		p        float64
		expected float64
	}{
		{"P50 of sorted sequence", []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, 50, 5},
		{"P100 returns max", []float64{10, 20, 30}, 100, 30},
		{"P0 returns min", []float64{10, 20, 30}, 0, 10},
		{"Empty slice returns 0", []float64{}, 95, 0},
		{"Single element", []float64{42}, 95, 42},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := percentile(tc.data, tc.p)
			if got != tc.expected {
				t.Errorf("percentile(%v, %v) = %v, want %v", tc.data, tc.p, got, tc.expected)
			}
		})
	}
}

func TestRoundToNearest(t *testing.T) {
	tests := []struct {
		x, base, expected float64
	}{
		{247, 10, 250},
		{241, 10, 240},
		{0, 10, 0},
		{100, 0, 100}, // zero base → return x unchanged
	}

	for _, tc := range tests {
		got := roundToNearest(tc.x, tc.base)
		if got != tc.expected {
			t.Errorf("roundToNearest(%v, %v) = %v, want %v", tc.x, tc.base, got, tc.expected)
		}
	}
}
