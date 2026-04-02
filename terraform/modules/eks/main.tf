# terraform/modules/eks/main.tf
#
# Creates an EKS cluster with:
#   - Two managed node groups: system (small, always on) + app (larger, scalable)
#   - IRSA (IAM Roles for Service Accounts) enabled via OIDC provider
#   - AWS Managed Add-ons: CoreDNS, kube-proxy, vpc-cni, EBS CSI driver
#   - Public endpoint enabled with CIDR allowlist (restrict this in prod!)
#
# This module does NOT install any Kubernetes-level resources.
# Helm charts (including Cost Guardian) are applied by the environments/
# layer using the kubernetes/helm Terraform providers.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.40"
    }
    tls = {
      source  = "hashicorp/tls"
      version = "~> 4.0"
    }
  }
}

# ── EKS Cluster ───────────────────────────────────────────────────────────────

resource "aws_eks_cluster" "main" {
  name    = var.cluster_name
  version = var.kubernetes_version

  role_arn = aws_iam_role.cluster.arn

  vpc_config {
    subnet_ids              = var.subnet_ids
    security_group_ids      = [aws_security_group.cluster.id]
    endpoint_private_access = true
    endpoint_public_access  = true
    # Restrict public API access to known CIDRs (your VPN, CI/CD, etc.)
    public_access_cidrs = var.allowed_cidr_blocks
  }

  # Structured logging — pipe to CloudWatch for audit trails.
  enabled_cluster_log_types = ["api", "audit", "authenticator", "controllerManager", "scheduler"]

  encryption_config {
    resources = ["secrets"]
    provider {
      key_arn = var.kms_key_arn
    }
  }

  depends_on = [
    aws_iam_role_policy_attachment.cluster_policy,
    aws_cloudwatch_log_group.eks,
  ]

  tags = var.tags
}

# ── OIDC provider for IRSA ────────────────────────────────────────────────────
# This is what allows pod-level IAM roles (e.g., for Cost Guardian to call
# the Pricing API without any credentials mounted in the pod).

data "tls_certificate" "eks_oidc" {
  url = aws_eks_cluster.main.identity[0].oidc[0].issuer
}

resource "aws_iam_openid_connect_provider" "eks" {
  client_id_list  = ["sts.amazonaws.com"]
  thumbprint_list = [data.tls_certificate.eks_oidc.certificates[0].sha1_fingerprint]
  url             = aws_eks_cluster.main.identity[0].oidc[0].issuer

  tags = var.tags
}

# ── IAM role for the cluster control plane ─────────────────────────────────────

resource "aws_iam_role" "cluster" {
  name = "${var.cluster_name}-cluster-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "eks.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })

  tags = var.tags
}

resource "aws_iam_role_policy_attachment" "cluster_policy" {
  role       = aws_iam_role.cluster.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonEKSClusterPolicy"
}

# ── Managed Node Groups ───────────────────────────────────────────────────────

# System node group: small instances for system pods (CoreDNS, CNI, Cost Guardian, etc.)
# These always run — no scale-to-0. t3.medium is enough for system workloads.
resource "aws_eks_node_group" "system" {
  cluster_name    = aws_eks_cluster.main.name
  node_group_name = "system"
  node_role_arn   = aws_iam_role.node.arn
  subnet_ids      = var.private_subnet_ids

  ami_type       = "AL2_x86_64"
  instance_types = ["t3.medium"]
  disk_size      = 50

  scaling_config {
    desired_size = 2
    min_size     = 2
    max_size     = 4
  }

  # System nodes get a taint so only system pods schedule here.
  taint {
    key    = "node-role.kubernetes.io/system"
    value  = "true"
    effect = "NO_SCHEDULE"
  }

  labels = {
    role = "system"
  }

  update_config {
    # Roll nodes one at a time during upgrades.
    max_unavailable = 1
  }

  depends_on = [aws_iam_role_policy_attachment.node_policies]
  tags       = merge(var.tags, { Name = "${var.cluster_name}-system" })
}

# Application node group: larger instances, scales with Cluster Autoscaler.
resource "aws_eks_node_group" "app" {
  cluster_name    = aws_eks_cluster.main.name
  node_group_name = "app"
  node_role_arn   = aws_iam_role.node.arn
  subnet_ids      = var.private_subnet_ids

  ami_type       = "AL2_x86_64"
  instance_types = var.app_instance_types # e.g., ["m6i.xlarge", "m6a.xlarge"]
  disk_size      = 100

  scaling_config {
    desired_size = var.app_desired_size
    min_size     = var.app_min_size
    max_size     = var.app_max_size
  }

  labels = {
    role = "app"
  }

  # Required tags for Cluster Autoscaler to discover this node group.
  tags = merge(var.tags, {
    Name                                                    = "${var.cluster_name}-app"
    "k8s.io/cluster-autoscaler/${var.cluster_name}"        = "owned"
    "k8s.io/cluster-autoscaler/enabled"                    = "true"
    "k8s.io/cluster-autoscaler/node-template/label/role"   = "app"
  })

  depends_on = [aws_iam_role_policy_attachment.node_policies]
}

# ── IAM role for nodes ────────────────────────────────────────────────────────

resource "aws_iam_role" "node" {
  name = "${var.cluster_name}-node-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })

  tags = var.tags
}

# Nodes need these three managed policies to function in EKS.
resource "aws_iam_role_policy_attachment" "node_policies" {
  for_each = toset([
    "arn:aws:iam::aws:policy/AmazonEKSWorkerNodePolicy",
    "arn:aws:iam::aws:policy/AmazonEKS_CNI_Policy",
    "arn:aws:iam::aws:policy/AmazonEC2ContainerRegistryReadOnly",
  ])

  role       = aws_iam_role.node.name
  policy_arn = each.value
}

# ── EKS Managed Add-ons ───────────────────────────────────────────────────────
# Using managed add-ons means AWS handles upgrades during cluster upgrades.

locals {
  addons = {
    "vpc-cni"            = "v1.16.4-eksbuild.2"
    "coredns"            = "v1.11.1-eksbuild.4"
    "kube-proxy"         = "v1.29.1-eksbuild.2"
    "aws-ebs-csi-driver" = "v1.28.0-eksbuild.1"
  }
}

resource "aws_eks_addon" "addons" {
  for_each = local.addons

  cluster_name             = aws_eks_cluster.main.name
  addon_name               = each.key
  addon_version            = each.value
  resolve_conflicts_on_create = "OVERWRITE"
  resolve_conflicts_on_update = "PRESERVE"

  tags = var.tags
}

# ── CloudWatch log group ───────────────────────────────────────────────────────

resource "aws_cloudwatch_log_group" "eks" {
  name              = "/aws/eks/${var.cluster_name}/cluster"
  retention_in_days = 30
  kms_key_id        = var.kms_key_arn

  tags = var.tags
}

# ── Security group for the cluster API endpoint ───────────────────────────────

resource "aws_security_group" "cluster" {
  name        = "${var.cluster_name}-cluster-sg"
  description = "EKS cluster API endpoint security group"
  vpc_id      = var.vpc_id

  # Allow nodes to communicate with the API server.
  ingress {
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = var.vpc_cidr_blocks
    description = "Allow nodes to call the Kubernetes API"
  }

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
    description = "Allow all egress (nodes need to pull images, etc.)"
  }

  tags = merge(var.tags, { Name = "${var.cluster_name}-cluster-sg" })
}
