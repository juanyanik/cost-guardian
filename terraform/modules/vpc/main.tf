# terraform/modules/vpc/main.tf
#
# Creates a production-ready VPC with:
#   - Public subnets (one per AZ) — for load balancers and NAT gateways
#   - Private subnets (one per AZ) — for EKS worker nodes
#   - Internet Gateway for public subnet egress
#   - NAT Gateways (one per AZ when single_nat_gateway=false) for private subnet egress
#   - Appropriate route tables and associations
#
# Subnet tagging follows the EKS convention so the AWS Load Balancer Controller
# can auto-discover subnets for creating ALBs and NLBs.

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.40"
    }
  }
}

# ── VPC ───────────────────────────────────────────────────────────────────────

resource "aws_vpc" "main" {
  cidr_block = var.cidr

  # Enable DNS resolution and hostnames — required for EKS.
  enable_dns_support   = true
  enable_dns_hostnames = true

  tags = merge(var.tags, {
    Name = var.name
    # Required for the AWS Load Balancer Controller to discover this VPC.
    "kubernetes.io/cluster/${var.name}" = "shared"
  })
}

# ── Internet Gateway ──────────────────────────────────────────────────────────

resource "aws_internet_gateway" "main" {
  vpc_id = aws_vpc.main.id

  tags = merge(var.tags, { Name = "${var.name}-igw" })
}

# ── Public subnets ────────────────────────────────────────────────────────────

resource "aws_subnet" "public" {
  count = length(var.public_subnets)

  vpc_id                  = aws_vpc.main.id
  cidr_block              = var.public_subnets[count.index]
  availability_zone       = var.availability_zones[count.index]
  # Auto-assign public IPs so load balancers can receive traffic.
  map_public_ip_on_launch = true

  tags = merge(var.tags, {
    Name = "${var.name}-public-${var.availability_zones[count.index]}"
    # Tag for EKS to discover public subnets for internet-facing load balancers.
    "kubernetes.io/role/elb"                        = "1"
    "kubernetes.io/cluster/${var.name}"             = "shared"
  })
}

resource "aws_route_table" "public" {
  vpc_id = aws_vpc.main.id

  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.main.id
  }

  tags = merge(var.tags, { Name = "${var.name}-public-rt" })
}

resource "aws_route_table_association" "public" {
  count = length(aws_subnet.public)

  subnet_id      = aws_subnet.public[count.index].id
  route_table_id = aws_route_table.public.id
}

# ── Private subnets ───────────────────────────────────────────────────────────

resource "aws_subnet" "private" {
  count = length(var.private_subnets)

  vpc_id            = aws_vpc.main.id
  cidr_block        = var.private_subnets[count.index]
  availability_zone = var.availability_zones[count.index]

  tags = merge(var.tags, {
    Name = "${var.name}-private-${var.availability_zones[count.index]}"
    # Tag for EKS to discover private subnets for internal load balancers.
    "kubernetes.io/role/internal-elb"               = "1"
    "kubernetes.io/cluster/${var.name}"             = "shared"
    # Required for Cluster Autoscaler to discover subnets.
    "k8s.io/cluster-autoscaler/${var.name}"        = "owned"
    "k8s.io/cluster-autoscaler/enabled"            = "true"
  })
}

# ── NAT Gateways ──────────────────────────────────────────────────────────────
# NAT Gateways allow private subnet resources (nodes) to reach the internet
# (for pulling images, calling AWS APIs, etc.) without being directly reachable.

resource "aws_eip" "nat" {
  # One EIP per NAT gateway. If single_nat_gateway=true, only create one.
  count  = var.single_nat_gateway ? 1 : length(var.availability_zones)
  domain = "vpc"

  # EIPs must be created after the IGW is attached to the VPC.
  depends_on = [aws_internet_gateway.main]

  tags = merge(var.tags, {
    Name = "${var.name}-nat-eip-${count.index}"
  })
}

resource "aws_nat_gateway" "main" {
  count = var.enable_nat_gateway ? (var.single_nat_gateway ? 1 : length(var.availability_zones)) : 0

  allocation_id = aws_eip.nat[count.index].id
  # Place each NAT gateway in the corresponding public subnet.
  subnet_id     = aws_subnet.public[count.index].id

  tags = merge(var.tags, {
    Name = "${var.name}-nat-${count.index}"
  })

  depends_on = [aws_internet_gateway.main]
}

# ── Private route tables ──────────────────────────────────────────────────────

resource "aws_route_table" "private" {
  # One route table per private subnet (or one shared if single_nat_gateway=true).
  count  = var.single_nat_gateway ? 1 : length(var.private_subnets)
  vpc_id = aws_vpc.main.id

  dynamic "route" {
    for_each = var.enable_nat_gateway ? [1] : []
    content {
      cidr_block     = "0.0.0.0/0"
      nat_gateway_id = aws_nat_gateway.main[var.single_nat_gateway ? 0 : count.index].id
    }
  }

  tags = merge(var.tags, {
    Name = "${var.name}-private-rt-${count.index}"
  })
}

resource "aws_route_table_association" "private" {
  count = length(aws_subnet.private)

  subnet_id      = aws_subnet.private[count.index].id
  route_table_id = aws_route_table.private[var.single_nat_gateway ? 0 : count.index].id
}
