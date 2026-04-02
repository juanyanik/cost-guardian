# Contributing to K8s Cost Guardian

Thanks for your interest in contributing. This document covers how to get started,
the development workflow, and what makes a good pull request.

---

## Getting started

```bash
# Fork the repo, then clone your fork
git clone https://github.com/<your-username>/k8s-cost-guardian.git
cd k8s-cost-guardian

# Bootstrap a local dev cluster
./scripts/dev-setup.sh

# Run the test suite
make test

# Run the operator locally against your kind cluster
make run
```

---

## Development workflow

1. Create a branch: `git checkout -b feat/your-feature` or `fix/your-bug`
2. Make your changes, following the code style below
3. Add or update tests
4. Run `make test lint` and make sure everything passes
5. Commit with a [Conventional Commits](https://www.conventionalcommits.org/) message:
   - `feat: add GCP Autopilot pricing support`
   - `fix: handle empty metrics gracefully`
   - `docs: update runbook with OOMKilled steps`
6. Open a PR against `main`

CI will run automatically. All checks must pass before merge.

---

## Code style

- Follow standard Go idioms (`gofmt`, `golangci-lint`)
- Add a doc comment to every exported function and type
- Add comments explaining *why*, not just *what*, especially for non-obvious decisions
- Keep functions short — if a function doesn't fit on one screen, consider splitting it
- Handle errors explicitly; never `_ = someFunc()` without a comment explaining why

---

## Adding a new cloud provider

1. Create `controller/pkg/cloud/<provider>.go`
2. Implement the `Pricer` interface:
   ```go
   type Pricer interface {
       HourlyRateForResources(cpuCores, memoryGiB float64) float64
   }
   ```
3. Register it in `NewPricer()` in `controller/pkg/cloud/aws.go`
4. Add the provider to the `--cloud-provider` flag documentation in `cmd/manager/main.go`
5. Add integration tests in `controller/pkg/cloud/<provider>_test.go`

---

## Reporting bugs

Open a GitHub Issue with:
- Kubernetes version and cloud provider
- Operator version (`kubectl describe pod -n cost-guardian ...`)
- Relevant logs (`kubectl logs -n cost-guardian ...`)
- What you expected vs. what happened

---

## Security vulnerabilities

Please do **not** open a public issue for security vulnerabilities.
Email `security@yourcompany.com` instead.
