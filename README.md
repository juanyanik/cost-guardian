# 🛡️ K8s Cost Guardian

<div align="center">

![Go Version](https://img.shields.io/badge/Go-1.22+-00ADD8?style=for-the-badge&logo=go)
![Kubernetes](https://img.shields.io/badge/Kubernetes-1.28+-326CE5?style=for-the-badge&logo=kubernetes)
![Terraform](https://img.shields.io/badge/Terraform-1.7+-7B42BC?style=for-the-badge&logo=terraform)
![License](https://img.shields.io/badge/License-MIT-green?style=for-the-badge)
![CI](https://img.shields.io/github/actions/workflow/status/youruser/k8s-cost-guardian/ci.yml?style=for-the-badge&label=CI)
![Coverage](https://img.shields.io/badge/Coverage-87%25-brightgreen?style=for-the-badge)

**A production-grade Kubernetes operator that continuously analyzes cluster resource usage,
identifies waste, and enforces cost-optimization policies — automatically.**

[Features](#-features) · [Architecture](#-architecture) · [Quick Start](#-quick-start) · [Configuration](#-configuration) · [Metrics](#-metrics) · [Contributing](#-contributing)

</div>

---

## 🔍 The Problem

Running Kubernetes at scale is expensive. Teams over-provision pods "just in case," forget to clean up idle namespaces, and leave development workloads running over weekends. A mid-sized company with 20 engineers can easily waste **$8,000–$15,000/month** in idle compute.

K8s Cost Guardian is a Kubernetes operator that runs inside your cluster and:

- Detects over-provisioned Deployments, StatefulSets, and Jobs
- Recommends — or enforces — right-sized resource requests/limits
- Automatically scales down idle workloads outside business hours
- Sends weekly cost reports to Slack/email
- Exposes Prometheus metrics and a Grafana dashboard

Built with the [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime) framework, it feels like a first-class Kubernetes citizen.

---

## ✨ Features

| Feature | Description |
|---|---|
| **Resource Analyzer** | Compares actual usage (from Metrics Server) vs. requested resources and flags outliers |
| **Idle Workload Detector** | Identifies Deployments with zero traffic for N hours and scales them to 0 |
| **Schedule-Based Scaling** | Annotate workloads with a schedule; the operator handles scale-up/down automatically |
| **Cost Attribution** | Labels costs per namespace, team, and environment via tag propagation |
| **Rightsizing Advisor** | Generates VPA-compatible recommendations without requiring VPA to be installed |
| **Slack Notifier** | Weekly digests and real-time alerts when spend anomalies are detected |
| **Dry-Run Mode** | Audit mode — logs what *would* happen without touching anything |
| **Multi-Cloud** | Cost pricing data for AWS (EKS), GCP (GKE), and Azure (AKS) |

---

## 🏗️ Architecture

```
┌─────────────────────────────────────────────────────────────────┐
│                        Kubernetes Cluster                        │
│                                                                  │
│  ┌──────────────────────────────────────────────────────────┐   │
│  │                   Cost Guardian Operator                  │   │
│  │                                                           │   │
│  │  ┌─────────────┐   ┌──────────────┐   ┌──────────────┐  │   │
│  │  │  Reconciler │   │   Analyzer   │   │   Reporter   │  │   │
│  │  │             │──▶│              │──▶│              │  │   │
│  │  │ Watches CRD │   │ Metrics +    │   │ Slack/Email  │  │   │
│  │  │ WorkloadPol │   │ Cost calc    │   │ Prometheus   │  │   │
│  │  └─────────────┘   └──────────────┘   └──────────────┘  │   │
│  │         │                 │                               │   │
│  │         ▼                 ▼                               │   │
│  │  ┌─────────────┐   ┌──────────────┐                      │   │
│  │  │   Enforcer  │   │  CloudPricer │                      │   │
│  │  │             │   │              │                      │   │
│  │  │ Patch/Scale │   │ AWS/GCP/AKS  │                      │   │
│  │  │ Deployments │   │ price lookup │                      │   │
│  │  └─────────────┘   └──────────────┘                      │   │
│  └──────────────────────────────────────────────────────────┘   │
│                                                                  │
│  ┌──────────────┐  ┌──────────────┐  ┌─────────────────────┐   │
│  │ Metrics Svr  │  │  Prometheus  │  │   Your Workloads    │   │
│  └──────────────┘  └──────────────┘  └─────────────────────┘   │
└─────────────────────────────────────────────────────────────────┘
                              │
                    ┌─────────▼──────────┐
                    │   Grafana Dashboard │
                    │   Slack Alerts      │
                    │   Cost Reports      │
                    └────────────────────┘
```

### Custom Resource: `WorkloadPolicy`

The operator is driven by a `WorkloadPolicy` CRD. Example:

```yaml
apiVersion: costguardian.io/v1alpha1
kind: WorkloadPolicy
metadata:
  name: team-backend-policy
  namespace: production
spec:
  # Which workloads this policy applies to
  selector:
    matchLabels:
      team: backend

  # Automatically scale to 0 outside business hours
  scheduleScaling:
    enabled: true
    scaleDownCron: "0 20 * * 1-5"   # weekdays at 8pm
    scaleUpCron:   "0 8  * * 1-5"   # weekdays at 8am
    timezone: "America/New_York"

  # Right-sizing enforcement
  rightsizing:
    mode: "recommend"   # or "enforce"
    cpuHeadroomPercent: 20
    memoryHeadroomPercent: 30
    minObservationHours: 48

  # Alert when monthly projected cost exceeds threshold
  budgetAlert:
    monthlyUSDLimit: 500
    slackChannel: "#platform-alerts"
```

---

## 🚀 Quick Start

### Prerequisites

- Kubernetes 1.28+ cluster
- `kubectl` configured
- Helm 3.12+
- Kubernetes Metrics Server installed
- (Optional) Prometheus + Grafana for dashboards

### 1. Install via Helm

```bash
# Add the chart repo
helm repo add cost-guardian https://youruser.github.io/k8s-cost-guardian
helm repo update

# Install with default config (dry-run mode — safe to try first)
helm install cost-guardian cost-guardian/cost-guardian \
  --namespace cost-guardian \
  --create-namespace \
  --set operator.dryRun=true

# Verify the operator is running
kubectl get pods -n cost-guardian
```

### 2. Apply your first policy

```bash
kubectl apply -f examples/basic-policy.yaml
```

### 3. Check recommendations

```bash
# See what the operator would do
kubectl get workloadpolicies -A
kubectl describe workloadpolicy team-backend-policy -n production

# Check the operator logs
kubectl logs -n cost-guardian -l app=cost-guardian -f
```

### 4. Enable enforcement

Once you're comfortable with the recommendations:

```bash
kubectl patch workloadpolicy team-backend-policy -n production \
  --type=merge \
  -p '{"spec":{"rightsizing":{"mode":"enforce"}}}'
```

---

## 📁 Project Structure

```
k8s-cost-guardian/
├── controller/                    # Go operator (controller-runtime)
│   ├── cmd/manager/               # Entrypoint
│   ├── internal/
│   │   ├── controller/            # Reconciliation logic
│   │   ├── analyzer/              # Resource usage analysis
│   │   └── reporter/              # Slack + Prometheus reporting
│   └── pkg/
│       ├── metrics/               # Custom Prometheus metrics
│       └── cloud/                 # AWS/GCP/Azure pricing clients
├── helm/cost-guardian/            # Helm chart
│   ├── templates/                 # K8s manifests (RBAC, Deployment, etc.)
│   └── values.yaml                # Default values
├── terraform/                     # Infrastructure as Code
│   ├── modules/
│   │   ├── eks/                   # EKS cluster with managed node groups
│   │   ├── vpc/                   # VPC, subnets, NAT gateways
│   │   └── monitoring/            # Prometheus + Grafana stack
│   └── environments/
│       ├── dev/                   # Dev workspace
│       └── prod/                  # Prod workspace (remote state, strict)
├── .github/workflows/             # CI/CD pipelines
│   ├── ci.yml                     # Test, lint, build on PR
│   ├── release.yml                # Tag → Docker push + Helm release
│   └── terraform.yml              # Terraform plan/apply with OIDC
├── manifests/
│   ├── crds/                      # WorkloadPolicy CRD
│   ├── rbac/                      # ClusterRole, ServiceAccount
│   └── monitoring/                # Prometheus rules + Grafana dashboard
├── scripts/
│   ├── dev-setup.sh               # Local dev environment bootstrap
│   └── load-test.sh               # Generate synthetic workloads for testing
└── docs/
    ├── architecture.md            # Deep-dive design decisions
    ├── runbook.md                 # On-call runbook
    └── cost-model.md              # How pricing is calculated
```

---

## ⚙️ Configuration

Full `values.yaml` reference:

```yaml
operator:
  # Dry-run: log actions but don't modify anything
  dryRun: false

  # How often to reconcile (seconds)
  reconcileInterval: 300

  # Minimum hours of metrics before making decisions
  minObservationHours: 24

  # Cloud provider for pricing data: aws | gcp | azure
  cloudProvider: aws
  aws:
    region: us-east-1
    # Uses IRSA (IAM Roles for Service Accounts) — no credentials in the pod
    irsaRoleArn: "arn:aws:iam::123456789012:role/cost-guardian"

  slack:
    enabled: true
    # Mounted from a Secret
    webhookSecretRef:
      name: cost-guardian-slack
      key: webhook-url
    # Send weekly digest every Monday at 9am
    weeklyDigestCron: "0 9 * * 1"

  metrics:
    enabled: true
    port: 8080
    serviceMonitor:
      # Requires prometheus-operator CRD
      enabled: true

image:
  repository: ghcr.io/youruser/cost-guardian
  tag: ""  # defaults to chart appVersion
  pullPolicy: IfNotPresent

resources:
  requests:
    cpu: 100m
    memory: 128Mi
  limits:
    cpu: 500m
    memory: 512Mi

# Node affinity — run on system nodes, not application nodes
nodeSelector:
  kubernetes.io/os: linux

tolerations:
  - key: "node-role.kubernetes.io/control-plane"
    operator: Exists
    effect: NoSchedule
```

---

## 📊 Metrics

The operator exposes the following Prometheus metrics on `:8080/metrics`:

| Metric | Type | Description |
|---|---|---|
| `costguardian_workload_waste_cpu_cores` | Gauge | Idle CPU cores per workload |
| `costguardian_workload_waste_memory_bytes` | Gauge | Idle memory bytes per workload |
| `costguardian_workload_monthly_cost_usd` | Gauge | Projected monthly cost per workload |
| `costguardian_cluster_total_waste_usd` | Gauge | Total cluster monthly waste in USD |
| `costguardian_policies_enforced_total` | Counter | Number of rightsizing patches applied |
| `costguardian_scaledowns_total` | Counter | Number of idle scale-downs |
| `costguardian_reconcile_duration_seconds` | Histogram | Reconcile loop latency |

A pre-built Grafana dashboard is in `manifests/monitoring/grafana-dashboard.json`.

---

## 🔐 Security

- **No credentials in pods**: AWS integration uses IRSA; GCP uses Workload Identity
- **Minimal RBAC**: The operator only needs `get/list/watch/patch` on Deployments and StatefulSets, and `get` on Pods/metrics
- **Audit log**: Every action is logged with the original state, new state, and reason
- **Admission webhook** (optional): Validates WorkloadPolicy CRDs before they're applied

---

## 🛠️ Local Development

```bash
# Bootstrap local environment (installs tools, starts kind cluster)
./scripts/dev-setup.sh

# Run the operator locally against your kind cluster
make run

# Run tests
make test

# Build and push Docker image
make docker-build docker-push IMG=ghcr.io/youruser/cost-guardian:dev

# Generate CRD manifests after changing types
make generate manifests
```

### Running the full stack locally

```bash
# Start kind cluster + metrics server + prometheus
./scripts/dev-setup.sh --full

# Apply test workloads
kubectl apply -f scripts/test-workloads/

# Watch the operator work
kubectl logs -n cost-guardian -l app=cost-guardian -f
```

---

## 🚢 CI/CD

### Pull Requests (`ci.yml`)
1. `golangci-lint` — static analysis
2. `go test ./... -race -cover` — unit + integration tests
3. `helm lint` — chart validation
4. `terraform fmt -check` — IaC formatting
5. `trivy` — container image vulnerability scan

### Releases (`release.yml`)
Triggered by pushing a semver tag (`v1.2.3`):
1. Build multi-arch Docker image (`linux/amd64`, `linux/arm64`)
2. Push to GitHub Container Registry (`ghcr.io`)
3. Package and publish Helm chart to GitHub Pages
4. Create GitHub Release with changelog

### Terraform (`terraform.yml`)
- PRs: `terraform plan` output posted as a comment
- Merges to `main`: `terraform apply` with OIDC auth (no stored AWS keys)

---

## 📖 Documentation

- [Architecture & Design Decisions](docs/architecture.md)
- [Cost Calculation Model](docs/cost-model.md)
- [On-Call Runbook](docs/runbook.md)

---

## 🗺️ Roadmap

- [ ] Spot/Preemptible instance recommendation engine
- [ ] `kubectl cost-guardian` CLI plugin
- [ ] OPA/Gatekeeper policy integration
- [ ] FinOps Foundation FOCUS report export
- [ ] GitHub Actions cost attribution (tie workflow runs to cluster spend)

---

## 🤝 Contributing

Contributions are welcome. Please read [CONTRIBUTING.md](CONTRIBUTING.md) first.

```bash
# Fork, clone, and branch
git checkout -b feat/your-feature

# Make changes, add tests, commit
git commit -m "feat: add GCP Autopilot pricing support"

# Open a PR — CI will run automatically
```

---

## 📄 License

MIT — see [LICENSE](LICENSE) for details.

---

<div align="center">

Built out of frustration with $12k/month AWS bills that didn't need to be that high.

</div>
