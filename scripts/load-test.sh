#!/usr/bin/env bash
# scripts/load-test.sh
#
# Deploys a set of synthetic workloads that simulate real-world over-provisioning
# patterns. Useful for testing Cost Guardian locally against a kind cluster.
#
# Usage:
#   ./scripts/load-test.sh           # deploy all test workloads
#   ./scripts/load-test.sh --clean   # remove all test workloads

set -euo pipefail

NAMESPACE="test-workloads"
CLEAN=false

for arg in "$@"; do
  [[ "$arg" == "--clean" ]] && CLEAN=true
done

if [[ "$CLEAN" == "true" ]]; then
  echo "Removing test workloads..."
  kubectl delete namespace "$NAMESPACE" --ignore-not-found
  echo "Done."
  exit 0
fi

echo "Deploying synthetic test workloads to namespace: $NAMESPACE"

kubectl apply -f - << 'EOF'
apiVersion: v1
kind: Namespace
metadata:
  name: test-workloads
  labels:
    cost-guardian: "enabled"
---
# Massively over-provisioned API server — classic "just in case" sizing.
# Requests 2 CPU + 2Gi but uses ~100m + 64Mi.
apiVersion: apps/v1
kind: Deployment
metadata:
  name: overprovisioned-api
  namespace: test-workloads
  labels:
    team: backend
    app: overprovisioned-api
    cost-guardian/schedule: "enabled"
spec:
  replicas: 3
  selector:
    matchLabels:
      app: overprovisioned-api
  template:
    metadata:
      labels:
        app: overprovisioned-api
        team: backend
    spec:
      containers:
        - name: api
          image: nginx:alpine
          resources:
            requests:
              cpu: "2"
              memory: 2Gi
            limits:
              cpu: "4"
              memory: 4Gi
---
# Worker that actually uses what it requests — should not be flagged.
apiVersion: apps/v1
kind: Deployment
metadata:
  name: well-sized-worker
  namespace: test-workloads
  labels:
    team: backend
    app: well-sized-worker
spec:
  replicas: 2
  selector:
    matchLabels:
      app: well-sized-worker
  template:
    metadata:
      labels:
        app: well-sized-worker
        team: backend
    spec:
      containers:
        - name: worker
          # stress-ng generates actual CPU load to simulate a real worker.
          image: alexeiled/stress-ng:latest
          command: ["stress-ng", "--cpu", "1", "--cpu-load", "75", "--timeout", "0"]
          resources:
            requests:
              cpu: 500m
              memory: 256Mi
            limits:
              cpu: "1"
              memory: 512Mi
---
# Batch job that runs over weekends but is left running 24/7.
# Perfect candidate for schedule-based scaling.
apiVersion: apps/v1
kind: Deployment
metadata:
  name: weekend-batch-job
  namespace: test-workloads
  labels:
    team: data
    app: weekend-batch
    cost-guardian/schedule: "enabled"
spec:
  replicas: 5
  selector:
    matchLabels:
      app: weekend-batch
  template:
    metadata:
      labels:
        app: weekend-batch
        team: data
    spec:
      containers:
        - name: batch
          image: busybox:latest
          command: ["sh", "-c", "while true; do sleep 60; done"]
          resources:
            requests:
              cpu: "1"
              memory: 1Gi
            limits:
              cpu: "2"
              memory: 2Gi
EOF

echo ""
echo "Test workloads deployed. Now apply a WorkloadPolicy:"
echo ""
echo "  kubectl apply -f examples/basic-policy.yaml"
echo ""
echo "Wait ~2 minutes for metrics to populate, then check findings:"
echo ""
echo "  kubectl describe workloadpolicy -n test-workloads"
echo ""
echo "To clean up: ./scripts/load-test.sh --clean"
