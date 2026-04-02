# Cost Calculation Model

This document explains exactly how Cost Guardian translates Kubernetes resource
usage into USD estimates. Understanding the model helps you interpret findings
and calibrate thresholds for your environment.

---

## Overview

Cost Guardian does **not** attempt to parse your cloud bill. Instead it uses a
**linear resource pricing model**: it looks up the hourly rate for CPU cores and
GiB of RAM in your cloud provider's on-demand pricing, then multiplies by actual
usage to get a projected monthly cost.

```
monthly_cost = (actual_cpu_cores × cpu_hourly_rate + actual_memory_gib × mem_hourly_rate) × 24 × 30
```

This is a conservative approximation — it ignores storage, network egress,
licensing, and support costs. It's intentionally simple so the numbers are
easy to reason about and audit.

---

## Actual Usage: P95, Not Average

For each workload, the operator fetches pod-level CPU and memory usage from the
Metrics Server once per reconcile interval. Because Metrics Server only provides
a point-in-time sample (not a histogram), the operator uses the **P95 across all
currently running pods** as a proxy for "typical peak usage".

```
actual_cpu = P95(cpu_usage_millicore across all pods) / 1000
actual_mem = P95(mem_usage_bytes across all pods) / (1024^3)
```

**Why P95 instead of average?**

- Average under-represents bursty workloads. A pod that uses 1 CPU for 5 minutes
  and 100m for the rest of the hour has an average of ~183m but needs 1 CPU
  available.
- P99 over-represents extreme outliers (a single restart spike, a GC pause).
- P95 is the standard capacity-planning percentile used by GCP Recommender,
  AWS Compute Optimizer, and the FinOps Foundation.

---

## Rightsizing Recommendations

Recommendations add a configurable headroom on top of P95:

```
recommended_cpu = round(P95_cpu × (1 + cpu_headroom_pct / 100), 10m)
recommended_mem = round(P95_mem × (1 + mem_headroom_pct / 100), 1MiB)
```

Defaults: `cpu_headroom_pct = 20`, `mem_headroom_pct = 30`.

Memory gets more headroom than CPU because:
- CPU is **compressible** — a pod that hits its CPU limit gets throttled, not killed.
- Memory is **incompressible** — a pod that exceeds its memory limit gets OOMKilled.

Recommendations are rounded to the nearest 10 millicores (CPU) and 1 MiB (memory)
to avoid generating noisy 1m/1-byte diffs in GitOps workflows.

---

## Waste Calculation

```
wasted_cpu = max(0, requested_cpu - P95_cpu)
wasted_mem = max(0, requested_mem - P95_mem)
```

Waste is clamped to zero — we never report negative waste, which would imply
the workload is under-resourced (that's a separate alert, not a cost-saving opportunity).

The **waste** represents resources that are reserved on a node but never used.
These resources cannot be scheduled to other pods, so they're effectively idle
capacity you're paying for.

---

## Cloud Pricing

### AWS

The operator calls the [AWS Pricing API](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/price-changes.html)
(`pricing:GetProducts`) to fetch the current on-demand hourly price for an
`m6i.large` instance in your configured region. It then splits this into per-vCPU
and per-GiB-RAM rates using a 70/30 ratio (approximating EC2's pricing structure).

```
m6i.large = 2 vCPU + 8 GiB RAM

cpu_hourly_rate = (m6i.large_price × 0.70) / 2
mem_hourly_rate = (m6i.large_price × 0.70) / 8
```

Pricing is cached for 24 hours to avoid hammering the API on every reconcile.
If the API call fails, fallback rates for us-east-1 are used:

| Region       | CPU ($/vCPU/hr) | Memory ($/GiB/hr) |
|---|---|---|
| us-east-1    | $0.0315         | $0.0040           |
| us-west-2    | $0.0315         | $0.0040           |
| eu-west-1    | $0.0357         | $0.0045           |
| ap-northeast-1 | $0.0378       | $0.0048           |

### GCP

Uses approximate `n2-standard` rates for the configured region. Full GCP
Cloud Billing API integration (with Workload Identity) is on the roadmap.

### Azure

Uses approximate `Dv3` series rates. Full Azure Retail Prices API integration
is on the roadmap.

---

## Example Calculation

A `Deployment` with 3 pods, each requesting `2000m CPU` and `2Gi` memory,
but only using `200m CPU` and `300Mi` memory:

```
P95 actual CPU  = 200m  = 0.20 cores
P95 actual mem  = 300Mi = 0.293 GiB

Requested CPU   = 2000m × 3 pods = 6.0 cores
Requested mem   = 2Gi × 3 pods   = 6.0 GiB

Wasted CPU      = 6.0 - (0.20 × 3) = 5.4 cores
Wasted memory   = 6.0 - (0.293 × 3) = 5.12 GiB

Monthly cost    = (0.60 × $0.0315 + 0.879 × $0.0040) × 24 × 30
               = ($0.0189 + $0.00352) × 720
               = $16.03/month

Recommended CPU = round(200m × 1.20, 10m) = 240m per pod
Recommended mem = round(300Mi × 1.30, 1Mi) = 390Mi per pod

Potential saving ≈ (5.4 × $0.0315 + 5.12 × $0.0040) × 24 × 30
                 = ($0.1701 + $0.0205) × 720
                 ≈ $137/month for this one deployment
```

---

## Limitations

- **Point-in-time only**: Metrics Server gives a snapshot, not a histogram. The
  operator can't distinguish a consistently idle pod from one that was just queried
  between spikes. This is why `minObservationHours` exists — longer windows give
  more confidence.

- **No spot/preemptible pricing**: The model uses on-demand rates. If you run on
  Spot instances, actual costs are lower — but Spot pricing is volatile, so
  on-demand rates give a stable upper bound for alerting.

- **No namespace overhead**: The model doesn't account for DaemonSets, system
  pods (CoreDNS, CNI), or node overhead. These are real costs but are shared
  infrastructure and harder to attribute to individual workloads.

- **No storage or network**: EBS volumes, S3 egress, and data transfer costs are
  not included. For storage-heavy workloads, actual costs will be higher than
  Cost Guardian reports.

---

## Interpreting Monthly Cost in Status

The `status.totalMonthlyCostUSD` field on a WorkloadPolicy reflects the **total
projected cost of all matched workloads based on actual usage** — not the cost
of what's wasted. Think of it as: "if we right-sized everything, this is what
we'd still need to pay."

The **savings opportunity** is:

```
savings = sum(finding.wastedCPU × cpu_rate + finding.wastedMemory × mem_rate) × 24 × 30
```

This value is visible in Grafana as `costguardian_cluster_total_waste_usd`.
