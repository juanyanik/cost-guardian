# Makefile
#
# Central task runner for the Cost Guardian project.
# Wraps Go, Docker, Helm, Terraform, and controller-gen commands
# so you don't have to remember the flags.
#
# Usage:
#   make help         — list all targets
#   make run          — run the operator locally against the current kubeconfig
#   make test         — run unit tests with coverage
#   make docker-build — build the container image
#   make deploy       — install/upgrade via Helm

# ── Config ────────────────────────────────────────────────────────────────────

# Image name — override with: make docker-build IMG=myrepo/cost-guardian:dev
IMG ?= ghcr.io/youruser/cost-guardian:dev

# Kubernetes namespace for the operator
NAMESPACE ?= cost-guardian

# Helm release name
HELM_RELEASE ?= cost-guardian

# controller-gen version (for generating CRDs and RBAC)
CONTROLLER_GEN_VERSION ?= v0.14.0

# Path to the Go binary directory (used for tool installs)
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

# ── Phony targets ─────────────────────────────────────────────────────────────

.PHONY: help fmt vet lint test test-e2e build docker-build docker-push \
        run deploy undeploy generate manifests install-crds uninstall-crds \
        setup-dev clean

# Default target — show help
help: ## Display this help message
	@awk 'BEGIN {FS = ":.*##"; printf "\n\033[1mUsage:\033[0m\n  make \033[36m<target>\033[0m\n\n\033[1mTargets:\033[0m\n"} \
	     /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

# ── Go ────────────────────────────────────────────────────────────────────────

fmt: ## Run go fmt against all Go code
	cd controller && go fmt ./...

vet: ## Run go vet
	cd controller && go vet ./...

lint: ## Run golangci-lint (install from https://golangci-lint.run)
	cd controller && golangci-lint run --timeout 5m

test: fmt vet ## Run unit tests with race detector and coverage
	cd controller && go test ./... \
	  -race \
	  -coverprofile=coverage.out \
	  -covermode=atomic \
	  -v
	cd controller && go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report: controller/coverage.html"

test-e2e: ## Run end-to-end tests against a live cluster (requires KUBECONFIG)
	cd controller && go test ./test/e2e/... -v -timeout 20m

build: ## Build the manager binary (linux/amd64)
	cd controller && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
	  go build -trimpath -ldflags="-s -w" -o bin/manager ./cmd/manager

# ── Docker ────────────────────────────────────────────────────────────────────

docker-build: ## Build multi-arch Docker image (requires buildx)
	docker buildx build \
	  --platform linux/amd64,linux/arm64 \
	  --tag $(IMG) \
	  --file controller/Dockerfile \
	  controller/

docker-push: ## Push Docker image to registry
	docker push $(IMG)

docker-build-push: docker-build docker-push ## Build and push in one step

# ── Code generation ───────────────────────────────────────────────────────────

generate: controller-gen ## Regenerate DeepCopy methods after changing API types
	cd controller && $(CONTROLLER_GEN) object:headerFile="../hack/boilerplate.go.txt" paths="./..."

manifests: controller-gen ## Regenerate CRD and RBAC manifests from kubebuilder markers
	cd controller && $(CONTROLLER_GEN) \
	  rbac:roleName=cost-guardian \
	  crd \
	  webhook \
	  paths="./..." \
	  output:crd:artifacts:config=../manifests/crds \
	  output:rbac:artifacts:config=../manifests/rbac

# ── Cluster operations ────────────────────────────────────────────────────────

install-crds: ## Install CRDs into the current cluster
	kubectl apply -f manifests/crds/

uninstall-crds: ## Remove CRDs from the current cluster (DESTRUCTIVE — deletes all WorkloadPolicy objects)
	kubectl delete -f manifests/crds/ --ignore-not-found

deploy: ## Install or upgrade Cost Guardian via Helm
	helm upgrade --install $(HELM_RELEASE) helm/cost-guardian \
	  --namespace $(NAMESPACE) \
	  --create-namespace \
	  --set operator.dryRun=true \
	  --wait

undeploy: ## Uninstall Cost Guardian (does not remove CRDs)
	helm uninstall $(HELM_RELEASE) --namespace $(NAMESPACE) --ignore-not-found

run: generate manifests ## Run operator locally against the current kubeconfig context
	@echo "Running against cluster: $$(kubectl config current-context)"
	cd controller && go run ./cmd/manager \
	  --dry-run=true \
	  --cloud-provider=aws \
	  --log-level=debug

# ── Dev environment ───────────────────────────────────────────────────────────

setup-dev: ## Bootstrap a local kind cluster + metrics server for development
	./scripts/dev-setup.sh

# ── Terraform ─────────────────────────────────────────────────────────────────

tf-plan-dev: ## Run terraform plan for the dev environment
	cd terraform/environments/dev && terraform init && terraform plan

tf-apply-dev: ## Apply terraform changes to dev (requires confirmation)
	cd terraform/environments/dev && terraform apply

tf-plan-prod: ## Run terraform plan for prod (read-only, safe to run)
	cd terraform/environments/prod && terraform init && terraform plan

# ── Housekeeping ──────────────────────────────────────────────────────────────

clean: ## Remove build artifacts
	rm -rf controller/bin controller/coverage.out controller/coverage.html

# ── Tool management ───────────────────────────────────────────────────────────

CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
controller-gen: $(LOCALBIN) ## Download controller-gen if not present
	@test -f $(CONTROLLER_GEN) && \
	  $(CONTROLLER_GEN) --version | grep -q $(CONTROLLER_GEN_VERSION) || \
	  GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_GEN_VERSION)
