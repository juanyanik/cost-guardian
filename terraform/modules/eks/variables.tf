# terraform/modules/eks/variables.tf

variable "cluster_name" {
  description = "Name of the EKS cluster. Used as a prefix for all related AWS resources."
  type        = string
}

variable "kubernetes_version" {
  description = "Kubernetes version for the EKS cluster. Always test upgrades in dev first."
  type        = string
  default     = "1.29"
}

variable "vpc_id" {
  description = "ID of the VPC in which to create the cluster."
  type        = string
}

variable "subnet_ids" {
  description = "All subnet IDs (public + private) passed to the cluster VPC config."
  type        = list(string)
}

variable "private_subnet_ids" {
  description = "Private subnet IDs where worker nodes are placed. Should span all AZs."
  type        = list(string)
}

variable "vpc_cidr_blocks" {
  description = "CIDR blocks of the VPC. Used to allow node → API server communication."
  type        = list(string)
}

variable "allowed_cidr_blocks" {
  description = "CIDRs allowed to reach the public EKS API endpoint (your VPN, office, CI)."
  type        = list(string)
  default     = ["0.0.0.0/0"] # Restrict this in production!
}

variable "kms_key_arn" {
  description = "ARN of the KMS key used for encrypting Kubernetes secrets and CloudWatch logs."
  type        = string
}

variable "app_instance_types" {
  description = "EC2 instance types for the app node group. List allows Spot fallback."
  type        = list(string)
  default     = ["m6i.xlarge", "m6a.xlarge", "m5.xlarge"]
}

variable "app_desired_size" {
  description = "Initial desired node count for the app node group."
  type        = number
  default     = 3
}

variable "app_min_size" {
  description = "Minimum node count for the app node group (Cluster Autoscaler lower bound)."
  type        = number
  default     = 1
}

variable "app_max_size" {
  description = "Maximum node count for the app node group (Cluster Autoscaler upper bound)."
  type        = number
  default     = 20
}

variable "tags" {
  description = "Tags applied to all AWS resources created by this module."
  type        = map(string)
  default     = {}
}
