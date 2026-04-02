# terraform/environments/prod/main.tf
#
# Production environment — uses remote state in S3 + DynamoDB locking.
# Apply requires MFA and is gated behind the Terraform CI/CD workflow
# (terraform.yml), which uses OIDC authentication — no long-lived AWS keys.

terraform {
  required_version = ">= 1.7"

  backend "s3" {
    bucket         = "yourcompany-terraform-state-prod"
    key            = "eks/cost-guardian/terraform.tfstate"
    region         = "us-east-1"
    encrypt        = true
    dynamodb_table = "yourcompany-terraform-locks"
  }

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
  region = "us-east-1"

  # Enforce MFA for production applies (via IAM policy on the CI role).
  # The GitHub Actions OIDC role requires mfa_auth = true in the session.
  default_tags {
    tags = {
      Environment = "prod"
      ManagedBy   = "terraform"
      Project     = "k8s-cost-guardian"
      Owner       = "platform-team"
    }
  }
}

# ── Data sources ──────────────────────────────────────────────────────────────

data "aws_eks_cluster" "main" {
  name = module.eks.cluster_name
}

data "aws_eks_cluster_auth" "main" {
  name = module.eks.cluster_name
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

# ── KMS key for secret encryption ─────────────────────────────────────────────

resource "aws_kms_key" "eks" {
  description             = "EKS secrets encryption key — prod"
  deletion_window_in_days = 30
  enable_key_rotation     = true

  tags = { Name = "cost-guardian-prod-eks" }
}

# ── VPC ───────────────────────────────────────────────────────────────────────

module "vpc" {
  source = "../../modules/vpc"

  name               = "cost-guardian-prod"
  cidr               = "10.0.0.0/16"
  availability_zones = ["us-east-1a", "us-east-1b", "us-east-1c"]

  # Three /20 private subnets for nodes (4096 IPs each — plenty of headroom).
  private_subnets = ["10.0.0.0/20", "10.0.16.0/20", "10.0.32.0/20"]
  # Three /24 public subnets for load balancers.
  public_subnets  = ["10.0.100.0/24", "10.0.101.0/24", "10.0.102.0/24"]

  enable_nat_gateway = true
  # Single NAT gateway per AZ for resilience (costs ~$45/mo per gateway).
  single_nat_gateway = false
}

# ── EKS cluster ───────────────────────────────────────────────────────────────

module "eks" {
  source = "../../modules/eks"

  cluster_name       = "cost-guardian-prod"
  kubernetes_version = "1.29"
  kms_key_arn        = aws_kms_key.eks.arn

  vpc_id              = module.vpc.vpc_id
  subnet_ids          = concat(module.vpc.private_subnet_ids, module.vpc.public_subnet_ids)
  private_subnet_ids  = module.vpc.private_subnet_ids
  vpc_cidr_blocks     = [module.vpc.vpc_cidr]

  # Only allow traffic from our corporate VPN and GitHub Actions IP ranges.
  allowed_cidr_blocks = var.allowed_cidr_blocks

  # Use a mix of instance types to allow Spot (future work) and better AZ spread.
  app_instance_types = ["m6i.2xlarge", "m6a.2xlarge", "m5.2xlarge"]
  app_min_size       = 3
  app_desired_size   = 6
  app_max_size       = 30
}

# ── Cost Guardian operator (via Helm) ─────────────────────────────────────────

resource "helm_release" "cost_guardian" {
  name             = "cost-guardian"
  repository       = "https://youruser.github.io/k8s-cost-guardian"
  chart            = "cost-guardian"
  version          = var.cost_guardian_version
  namespace        = "cost-guardian"
  create_namespace = true

  # Production runs in enforce mode — recommendations are applied automatically.
  set {
    name  = "operator.dryRun"
    value = "false"
  }

  set {
    name  = "operator.cloudProvider"
    value = "aws"
  }

  set {
    name  = "operator.aws.irsaRoleArn"
    value = aws_iam_role.cost_guardian.arn
  }

  set {
    name  = "operator.slack.enabled"
    value = "true"
  }

  set {
    name  = "metrics.serviceMonitor.enabled"
    value = "true"
  }

  # Don't let Terraform destroy this on a botched plan — require explicit targeting.
  lifecycle {
    prevent_destroy = true
  }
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
  name               = "cost-guardian-prod-irsa"
  assume_role_policy = data.aws_iam_policy_document.cost_guardian_assume.json

  tags = { Purpose = "IRSA role for Cost Guardian operator" }
}

resource "aws_iam_role_policy" "cost_guardian_pricing" {
  name = "pricing-read"
  role = aws_iam_role.cost_guardian.id

  # The operator only needs to read pricing data — nothing else.
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["pricing:GetProducts", "pricing:DescribeServices"]
      Resource = "*"
    }]
  })
}
