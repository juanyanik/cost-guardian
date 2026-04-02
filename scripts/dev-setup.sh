#!/usr/bin/env bash
# scripts/dev-setup.sh
#
# Bootstraps a complete local development environment for Cost Guardian.
# Installs required CLI tools, creates a kind cluster, and deploys the
# Metrics Server so the operator has something to talk to.
#
# Usage:
#   ./scripts/dev-setup.sh           # minimal (kind + metrics-server)
#   ./scripts/dev-setup.sh --full    # adds prometheus + grafana stack
#
# Requirements: Docker, Homebrew (macOS) or apt (Linux)
# Tested on: macOS 14+, Ubuntu 22.04

set -euo pipefail

FULL_STACK=false
KIND_CLUSTER_NAME="cost-guardian-dev"
KIND_K8S_VERSION="v1.29.2"

# ── Argument parsing ──────────────────────────────────────────────────────────
for arg in "$@"; do
  case $arg in
    --full) FULL_STACK=true ;;
    *) echo "Unknown argument: $arg"; exit 1 ;;
  esac
done

# ── Helpers ───────────────────────────────────────────────────────────────────
info()    { echo -e "\033[1;34m[INFO]\033[0m $*"; }
success() { echo -e "\033[1;32m[OK]\033[0m $*"; }
warn()    { echo -e "\033[1;33m[WARN]\033[0m $*"; }
die()     { echo -e "\033[1;31m[ERROR]\033[0m $*"; exit 1; }

command_exists() { command -v "$1" &>/dev/null; }

# ── Detect OS ─────────────────────────────────────────────────────────────────
OS="$(uname -s)"
ARCH="$(uname -m)"
[[ "$ARCH" == "x86_64" ]] && ARCH="amd64"
[[ "$ARCH" == "aarch64" ]] && ARCH="arm64"

install_brew_pkg() {
  if ! command_exists "$1"; then
    info "Installing $1..."
    brew install "$2"
  else
    success "$1 already installed"
  fi
}

install_apt_pkg() {
  if ! command_exists "$1"; then
    info "Installing $1..."
    sudo apt-get install -y "$2"
  else
    success "$1 already installed"
  fi
}

# ── Install required CLI tools ────────────────────────────────────────────────
info "Checking required tools..."

if [[ "$OS" == "Darwin" ]]; then
  command_exists brew || die "Homebrew is required on macOS — https://brew.sh"
  install_brew_pkg docker   docker
  install_brew_pkg kind     kind
  install_brew_pkg kubectl  kubernetes-cli
  install_brew_pkg helm     helm
  install_brew_pkg go       go
elif [[ "$OS" == "Linux" ]]; then
  sudo apt-get update -q

  # Docker
  if ! command_exists docker; then
    info "Installing Docker..."
    curl -fsSL https://get.docker.com | sh
    sudo usermod -aG docker "$USER"
    warn "Added $USER to docker group — you may need to log out and back in"
  fi

  # kind
  if ! command_exists kind; then
    info "Installing kind..."
    curl -Lo /tmp/kind "https://kind.sigs.k8s.io/dl/v0.22.0/kind-linux-${ARCH}"
    chmod +x /tmp/kind && sudo mv /tmp/kind /usr/local/bin/kind
  fi

  # kubectl
  if ! command_exists kubectl; then
    info "Installing kubectl..."
    curl -LO "https://dl.k8s.io/release/$(curl -sL https://dl.k8s.io/release/stable.txt)/bin/linux/${ARCH}/kubectl"
    chmod +x kubectl && sudo mv kubectl /usr/local/bin/kubectl
  fi

  # helm
  if ! command_exists helm; then
    info "Installing Helm..."
    curl https://raw.githubusercontent.com/helm/helm/main/scripts/get-helm-3 | bash
  fi
else
  die "Unsupported OS: $OS"
fi

success "All required tools are installed"

# ── Create kind cluster ───────────────────────────────────────────────────────
if kind get clusters 2>/dev/null | grep -q "^${KIND_CLUSTER_NAME}$"; then
  warn "kind cluster '${KIND_CLUSTER_NAME}' already exists — skipping creation"
  warn "To recreate: kind delete cluster --name ${KIND_CLUSTER_NAME} && ./scripts/dev-setup.sh"
else
  info "Creating kind cluster '${KIND_CLUSTER_NAME}' with Kubernetes ${KIND_K8S_VERSION}..."

  # Write a kind config with port mappings for local access.
  cat > /tmp/kind-config.yaml <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: ${KIND_CLUSTER_NAME}
nodes:
  - role: control-plane
    image: kindest/node:${KIND_K8S_VERSION}
    kubeadmConfigPatches:
      - |
        kind: InitConfiguration
        nodeRegistration:
          kubeletExtraArgs:
            node-labels: "ingress-ready=true"
  - role: worker
    image: kindest/node:${KIND_K8S_VERSION}
  - role: worker
    image: kindest/node:${KIND_K8S_VERSION}
EOF

  kind create cluster --config /tmp/kind-config.yaml
  success "kind cluster created"
fi

kubectl config use-context "kind-${KIND_CLUSTER_NAME}"
info "kubectl context: $(kubectl config current-context)"

# ── Install Metrics Server ────────────────────────────────────────────────────
info "Installing Metrics Server..."
kubectl apply -f https://github.com/kubernetes-sigs/metrics-server/releases/latest/download/components.yaml

# kind clusters use self-signed certs, so we need to disable TLS verification
# for the Metrics Server to work. Only do this in local dev — never in prod.
kubectl patch deployment metrics-server \
  -n kube-system \
  --type='json' \
  -p='[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'

info "Waiting for Metrics Server to be ready..."
kubectl rollout status deployment/metrics-server -n kube-system --timeout=120s
success "Metrics Server is ready"

# ── Install CRDs ─────────────────────────────────────────────────────────────
info "Installing Cost Guardian CRDs..."
kubectl apply -f manifests/crds/
success "CRDs installed"

# ── Full stack: Prometheus + Grafana ──────────────────────────────────────────
if [[ "$FULL_STACK" == "true" ]]; then
  info "Installing kube-prometheus-stack (Prometheus + Grafana)..."

  helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
  helm repo update

  helm upgrade --install kube-prometheus-stack prometheus-community/kube-prometheus-stack \
    --namespace monitoring \
    --create-namespace \
    --set grafana.adminPassword=admin \
    --set prometheus.prometheusSpec.retention=7d \
    --wait --timeout 5m

  success "Prometheus stack installed"

  # Import the Cost Guardian Grafana dashboard.
  GRAFANA_POD=$(kubectl get pods -n monitoring -l app.kubernetes.io/name=grafana -o jsonpath='{.items[0].metadata.name}')
  kubectl cp manifests/monitoring/grafana-dashboard.json \
    "monitoring/${GRAFANA_POD}:/tmp/cost-guardian-dashboard.json"

  info "To access Grafana: kubectl port-forward -n monitoring svc/kube-prometheus-stack-grafana 3000:80"
  info "Username: admin, Password: admin"
fi

# ── Apply sample workloads ────────────────────────────────────────────────────
info "Applying sample workloads for testing..."
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: Namespace
metadata:
  name: test-workloads
  labels:
    cost-guardian: "enabled"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: over-provisioned-api
  namespace: test-workloads
  labels:
    team: backend
    app: sample-api
spec:
  replicas: 3
  selector:
    matchLabels:
      app: sample-api
  template:
    metadata:
      labels:
        app: sample-api
        team: backend
    spec:
      containers:
        - name: api
          image: nginx:alpine
          # Massively over-provisioned — this is what Cost Guardian will flag
          resources:
            requests:
              cpu: "2"
              memory: 2Gi
            limits:
              cpu: "4"
              memory: 4Gi
EOF

success "Sample workloads created in 'test-workloads' namespace"

# ── Summary ───────────────────────────────────────────────────────────────────
echo ""
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "  Cost Guardian dev environment is ready 🚀"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "  Cluster:   ${KIND_CLUSTER_NAME}"
echo "  Context:   kind-${KIND_CLUSTER_NAME}"
echo ""
echo "  Next steps:"
echo "    1. Run the operator locally:    make run"
echo "    2. Apply a policy:              kubectl apply -f examples/basic-policy.yaml"
echo "    3. Watch it work:               kubectl get wp -A -w"
echo ""
[[ "$FULL_STACK" == "true" ]] && echo "  Grafana:   kubectl port-forward -n monitoring svc/kube-prometheus-stack-grafana 3000:80"
echo ""
