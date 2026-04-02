# terraform/environments/dev/main.tf
#
# Development environment — uses local state by default for simplicity.
# Switch to remote state when the team grows beyond one person:
#
#   terraform {
#     backend "s3" {
#       bucket = "yourcompany-terraform-state-dev"
#       key    = "eks/cost-guardian/terraform.tfstate"
#       region = "us-east-1"
#     }
#   }
#
# Dev is intentionally cheaper than prod:
#   - Single NAT gateway (saves ~$90/month vs. one per AZ)
#   - Smaller node instances (t3.large instead of m6i.2xlarge)
#   - operator runs in dry-run mode so nothing gets patched automatically
#   - Cost Guardian version is pinned per env so dev can trial newer releases

terraform {
  required_version = ">= 1.7"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.40"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.27"
    }
    helm = {
      source  = "hashicorp/helm"
      version = "~> 2.12"
    }
  }
}

provider "aws" {
  region = var.aws_region

  default_tags {
    tags = {
      Environment = "dev"
      ManagedBy   = "terraform"
      Project     = "k8s-cost-guardian"
      Owner       = "platform-team"
    }
  }
}

# ── Data sources ──────────────────────────────────────────────────────────────

data "aws_eks_cluster" "main" {
  name       = module.eks.cluster_name
  depends_on = [module.eks]
}

data "aws_eks_cluster_auth" "main" {
  name       = module.eks.cluster_name
  depends_on = [module.eks]
}

provider "kubernetes" {
  host                   = data.aws_eks_cluster.main.endpoint
  cluster_ca_certificate = base64decode(data.aws_eks_cluster.main.certificate_authority[0].data)
  token                  = data.aws_eks_cluster_auth.main.token
}

provider "helm" {
  kubernetes {
    host                   = data.aws_eks_cluster.main.endpoint
    cluster_ca_certificate = base64decode(data.aws_eks_cluster.main.certificate_authority[0].data)
    token                  = data.aws_eks_cluster_auth.main.token
  }
}

# ── KMS key ───────────────────────────────────────────────────────────────────
# Even dev encrypts secrets — it's a one-time setup and removes an entire
# class of credential exposure risk.

resource "aws_kms_key" "eks" {
  description             = "EKS secrets encryption key — dev"
  deletion_window_in_days = 7  # Shorter than prod — dev clusters get recreated often
  enable_key_rotation     = true

  tags = { Name = "cost-guardian-dev-eks" }
}

# ── VPC ───────────────────────────────────────────────────────────────────────

module "vpc" {
  source = "../../modules/vpc"

  name               = "cost-guardian-dev"
  cidr               = "10.1.0.0/16"  # Different CIDR from prod to allow VPC peering later
  availability_zones = ["${var.aws_region}a", "${var.aws_region}b"]

  # Two /20 private subnets — smaller than prod but still plenty for dev workloads
  private_subnets = ["10.1.0.0/20", "10.1.16.0/20"]
  public_subnets  = ["10.1.100.0/24", "10.1.101.0/24"]

  enable_nat_gateway = true
  # Single NAT gateway is fine for dev — AZ-level resilience isn't required
  single_nat_gateway = true
}

# ── EKS cluster ───────────────────────────────────────────────────────────────

module "eks" {
  source = "../../modules/eks"

  cluster_name       = "cost-guardian-dev"
  kubernetes_version = var.kubernetes_version
  kms_key_arn        = aws_kms_key.eks.arn

  vpc_id             = module.vpc.vpc_id
  subnet_ids         = concat(module.vpc.private_subnet_ids, module.vpc.public_subnet_ids)
  private_subnet_ids = module.vpc.private_subnet_ids
  vpc_cidr_blocks    = [module.vpc.vpc_cidr]

  # Dev: allow all (lock this down to VPN CIDRs in your setup)
  allowed_cidr_blocks = ["0.0.0.0/0"]

  # Smaller, cheaper instances for dev workloads
  app_instance_types = ["t3.large", "t3a.large"]
  app_min_size       = 1
  app_desired_size   = 2
  app_max_size       = 6
}

# ── Cost Guardian operator ────────────────────────────────────────────────────

resource "helm_release" "cost_guardian" {
  name             = "cost-guardian"
  repository       = "https://youruser.github.io/k8s-cost-guardian"
  chart            = "cost-guardian"
  version          = var.cost_guardian_version
  namespace        = "cost-guardian"
  create_namespace = true

  # Dev always runs in dry-run — we observe but never patch
  set {
    name  = "operator.dryRun"
    value = "true"
  }

  set {
    name  = "operator.cloudProvider"
    value = "aws"
  }

  set {
    name  = "operator.aws.irsaRoleArn"
    value = aws_iam_role.cost_guardian.arn
  }

  # Lower observation threshold in dev so we get results faster
  set {
    name  = "operator.minObservationHours"
    value = "1"
  }

  set {
    name  = "log.level"
    value = "debug"
  }

  depends_on = [module.eks]
}

# ── IRSA role for Cost Guardian ────────────────────────────────────────────────

data "aws_iam_policy_document" "cost_guardian_assume" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRoleWithWebIdentity"]

    principals {
      type        = "Federated"
      identifiers = [module.eks.oidc_provider_arn]
    }

    condition {
      test     = "StringEquals"
      variable = "${module.eks.oidc_issuer_url}:sub"
      values   = ["system:serviceaccount:cost-guardian:cost-guardian"]
    }

    condition {
      test     = "StringEquals"
      variable = "${module.eks.oidc_issuer_url}:aud"
      values   = ["sts.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "cost_guardian" {
  name               = "cost-guardian-dev-irsa"
  assume_role_policy = data.aws_iam_policy_document.cost_guardian_assume.json

  tags = { Purpose = "IRSA role for Cost Guardian operator — dev" }
}

resource "aws_iam_role_policy" "cost_guardian_pricing" {
  name = "pricing-read"
  role = aws_iam_role.cost_guardian.id

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["pricing:GetProducts", "pricing:DescribeServices"]
      Resource = "*"
    }]
  })
}
