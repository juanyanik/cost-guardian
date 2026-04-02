# On-Call Runbook: Cost Guardian

Use this runbook when investigating alerts or unexpected operator behavior.

---

## Operator is not reconciling

**Symptoms**: `costguardian_reconcile_duration_seconds` has no new samples.
WorkloadPolicy `.status.lastEvaluationTime` is stale.

**Steps**:

```bash
# 1. Check if the operator pod is running
kubectl get pods -n cost-guardian

# 2. Check logs for errors
kubectl logs -n cost-guardian -l app=cost-guardian --tail=100

# 3. Check if leader election is stuck
kubectl get lease -n cost-guardian

# 4. Check if the CRDs are installed
kubectl get crd workloadpolicies.costguardian.io

# 5. If the pod is in CrashLoopBackOff, describe it
kubectl describe pod -n cost-guardian -l app=cost-guardian
```

**Common causes**:
- Metrics Server is down → operator can't fetch pod metrics, reconcile loop exits early
- RBAC misconfigured → check `kubectl auth can-i list pods --as=system:serviceaccount:cost-guardian:cost-guardian`
- IRSA role not configured → pricing API calls fail, but operator should still work (uses fallback rates)

---

## Workloads were unexpectedly scaled to 0

**Symptoms**: A Deployment has 0 replicas; team reports a service outage.

**Steps**:

```bash
# 1. Check if a WorkloadPolicy caused the scale-down
kubectl get workloadpolicies -A

# 2. Check the Deployment's annotations for the pre-scaledown replica count
kubectl get deployment <name> -n <namespace> -o jsonpath='{.metadata.annotations}'

# 3. Check Kubernetes events on the Deployment
kubectl describe deployment <name> -n <namespace> | grep -A5 Events

# 4. Restore replicas immediately
kubectl scale deployment <name> -n <namespace> --replicas=3

# 5. Disable schedule scaling in the policy while you investigate
kubectl patch workloadpolicy <policy-name> -n <namespace> \
  --type=merge \
  -p '{"spec":{"scheduleScaling":{"enabled":false}}}'
```

**Prevention**: Use PodDisruptionBudgets on critical services to prevent
the operator from scaling them below minimum replicas.

---

## Resource requests were changed unexpectedly

**Symptoms**: A Deployment rolled out unexpectedly; resource requests changed.

**Steps**:

```bash
# 1. Find what policy covers this deployment
kubectl get workloadpolicies -n <namespace>
kubectl describe workloadpolicy <name> -n <namespace>

# 2. Check operator events on the Deployment
kubectl get events -n <namespace> --field-selector reason=Rightsized

# 3. Revert the resource requests
kubectl set resources deployment <name> -n <namespace> \
  -c <container> \
  --requests=cpu=<original>,memory=<original>

# 4. Switch the policy back to recommend mode
kubectl patch workloadpolicy <policy-name> -n <namespace> \
  --type=merge \
  -p '{"spec":{"rightsizing":{"mode":"recommend"}}}'
```

---

## Budget alert firing continuously

**Symptoms**: Slack is flooded with budget alerts for the same policy.

**Steps**:

```bash
# 1. Check the current projected cost
kubectl get workloadpolicy <name> -n <namespace> \
  -o jsonpath='{.status.totalMonthlyCostUSD}'

# 2. See the top offenders
kubectl get workloadpolicy <name> -n <namespace> \
  -o jsonpath='{.status.findings}' | jq '.'

# 3. Temporarily increase the budget limit to stop alerts
kubectl patch workloadpolicy <name> -n <namespace> \
  --type=merge \
  -p '{"spec":{"budgetAlert":{"monthlyUSDLimit":9999}}}'
```

**Fix**: Either reduce the actual workload cost (via enforce mode or manual
rightsizing), or adjust the budget limit to a realistic value.

---

## Operator pod is OOMKilled

**Symptoms**: `kubectl describe pod -n cost-guardian` shows OOMKilled.

**Steps**:

```bash
# Increase the memory limit in values.yaml and upgrade
helm upgrade cost-guardian cost-guardian/cost-guardian \
  --namespace cost-guardian \
  --set resources.limits.memory=1Gi \
  --set resources.requests.memory=256Mi
```

The operator shouldn't need more than 256Mi for up to ~500 Deployments.
If it does, check for a metrics cardinality explosion in Prometheus.

---

## Useful commands reference

```bash
# See all policies and their current cost summary
kubectl get workloadpolicies -A

# Full details on a policy including all findings
kubectl describe workloadpolicy <name> -n <namespace>

# Live operator logs
kubectl logs -n cost-guardian -l app=cost-guardian -f

# Check operator metrics
kubectl port-forward -n cost-guardian svc/cost-guardian 8080:8080
curl localhost:8080/metrics | grep costguardian_

# Force an immediate reconcile by touching the policy
kubectl annotate workloadpolicy <name> -n <namespace> \
  costguardian.io/force-reconcile="$(date +%s)" --overwrite
```
