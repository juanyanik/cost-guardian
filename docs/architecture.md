# Architecture & Design Decisions

This document explains the key design choices behind Cost Guardian, and the
tradeoffs considered at each decision point. It's intended for contributors,
on-call engineers, and anyone evaluating the project.

---

## Why a Kubernetes Operator (not a cronjob or external tool)?

Three alternatives were evaluated:

| Approach | Pros | Cons |
|---|---|---|
| **External script / cronjob** | Simple to start | No leader election, no retry logic, hard to observe |
| **VPA (Vertical Pod Autoscaler)** | Built-in | Complex ops, requires webhook, no cost attribution |
| **Custom operator (this project)** | First-class K8s citizen, reconciliation loop, events, status | More code upfront |

The operator model wins because:
- It leverages the Kubernetes control loop: state is always eventually consistent,
  even if the operator crashes and restarts.
- It uses the status subresource to expose findings as machine-readable data
  (visible via `kubectl`, queryable by other tools).
- It integrates naturally with Prometheus, RBAC, and GitOps.

---

## Reconciliation model

The `WorkloadPolicyReconciler` follows the standard controller-runtime pattern:

```
event (CRD change / Deployment change / timer) 
  → enqueue WorkloadPolicy name
    → Reconcile(ctx, req)
      → fetch state
      → compute desired state
      → patch if needed
      → update status
      → re-queue after interval
```

Key properties:
- **Idempotent**: running `Reconcile` twice in a row produces the same result.
- **Level-triggered, not edge-triggered**: we don't react to "what changed" but
  to "what is the current state". This means missed events are harmless.
- **Conservative**: we compare recommendations against current state before patching.
  A `Reconcile` that finds nothing to do emits no API calls.

---

## Metrics data source: Metrics Server vs. Prometheus

We use the **Kubernetes Metrics Server** as the primary data source because:
1. It's available in almost every managed Kubernetes cluster (EKS, GKE, AKS).
2. It requires no additional setup for the operator to use (no ServiceMonitor needed).
3. The API is stable and first-class (`metrics.k8s.io`).

The limitation is that Metrics Server only stores the **most recent** sample (~1 minute
window). This is why we require `minObservationHours` to be set before acting: we
don't have long-term data ourselves, but we use the fact that the controller runs
continuously and builds confidence over time before enforcing.

A future enhancement will optionally source from **Prometheus** (longer retention,
histogram quantiles) when a ServiceMonitor is configured.

---

## P95 vs. P99 vs. average for rightsizing

We use the **P95 of current pod usage** as the basis for recommendations because:

- **Average** under-provisions — transient spikes cause OOMKills or CPU throttling.
- **P99** over-provisions — extreme outliers inflate the recommendation unnecessarily.
- **P95** is the industry standard for capacity planning (used by GCP's rightsizer,
  AWS Compute Optimizer, and most FinOps frameworks).

The headroom percentage (default: 20% CPU, 30% memory) is added on top of P95.
Memory gets more headroom because it's incompressible — an OOMKill is a harder
failure than CPU throttling.

---

## Enforce vs. Recommend mode

This was a deliberate design decision to build trust gradually:

- **recommend**: Zero risk. Findings are written to `.status` only. Teams can
  review via `kubectl describe wp` or Grafana before committing to enforcement.
- **enforce**: The operator patches Deployment resource requests. Kubernetes
  triggers a rolling update. In-flight requests are handled gracefully by the
  PodDisruptionBudget (if configured by the team).

We always recommend starting in `recommend` mode for at least 48–72 hours.

---

## Schedule-based scaling: why cron, not KEDA?

[KEDA](https://keda.sh) is excellent for event-driven scaling, but it's a heavy
dependency (CRDs, admission webhooks, a running controller). Many clusters don't
have it installed.

Cost Guardian's schedule scaling is intentionally simple:
- Two cron expressions (scale-down, scale-up)
- The current replica count is saved in an annotation before scaling to 0
- On scale-up, the annotation is read and the replica count is restored

This avoids any dependency beyond the Metrics Server, and the implementation is
~80 lines of Go that's easy to reason about and test.

---

## IRSA and credential management

The operator intentionally has **no mechanism to accept AWS credentials** directly.
All cloud provider authentication goes through:

- **AWS**: IRSA (IAM Roles for Service Accounts) via OIDC federation
- **GCP**: Workload Identity
- **Azure**: Azure AD Pod Identity / Workload Identity

This design choice means:
- No `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` in the pod spec
- No Kubernetes Secrets containing cloud credentials
- Credentials rotate automatically via the cloud provider's token refresh
- The IAM role is limited to `pricing:GetProducts` — minimal blast radius

---

## Leader election

The operator uses controller-runtime's built-in leader election via Kubernetes
Lease objects. This means:
- You can run `replicaCount: 2` for HA without split-brain issues
- Only the leader reconciles; the follower stays warm and ready to take over
- Failover happens within ~15 seconds (configurable lease duration)

In practice, most teams run `replicaCount: 1` since the operator isn't
latency-critical — a brief outage just means no new patches until it restarts.

---

## Why not VPA admission webhook?

The Vertical Pod Autoscaler can evict and replace pods to resize them. We don't
use VPA because:

1. It requires an admission webhook, which adds latency to every pod creation.
2. It can evict pods at unexpected times, which surprises application teams.
3. It doesn't support schedule-based scaling or cost attribution natively.
4. Many clusters (especially regulated environments) can't install webhooks.

Cost Guardian generates VPA-compatible recommendation format so teams who do
have VPA can use our data as input.

---

## Testing strategy

| Layer | What we test | Tool |
|---|---|---|
| Unit | Analyzer math, cron parsing, pricer fallback | `go test` |
| Integration | Reconciler against a fake API server | `envtest` (controller-runtime) |
| E2E | Full operator against a kind cluster | `go test ./test/e2e/...` |

The unit test suite runs in < 2 seconds and needs no cluster.
The e2e suite runs in CI against a kind cluster spun up by the `ci.yml` workflow.
