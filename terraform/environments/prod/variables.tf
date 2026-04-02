# terraform/environments/prod/variables.tf

variable "aws_region" {
  description = "AWS region for the production cluster."
  type        = string
  default     = "us-east-1"
}

variable "kubernetes_version" {
  description = "Kubernetes version for the EKS cluster. Always test upgrades in dev first."
  type        = string
  default     = "1.29"
}

variable "cost_guardian_version" {
  description = "Helm chart version of Cost Guardian to deploy to production."
  type        = string
  default     = "0.3.0"
}

variable "allowed_cidr_blocks" {
  description = <<-EOT
    CIDRs allowed to reach the EKS public API endpoint.
    Restrict this to your VPN/office CIDRs in production.
    Example: ["203.0.113.0/24", "198.51.100.5/32"]
  EOT
  type        = list(string)
  # Default is open for bootstrapping — lock this down immediately after cluster creation.
  default     = ["0.0.0.0/0"]
}
