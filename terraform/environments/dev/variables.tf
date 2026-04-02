# terraform/environments/dev/variables.tf

variable "aws_region" {
  description = "AWS region for the dev cluster."
  type        = string
  default     = "us-east-1"
}

variable "kubernetes_version" {
  description = "Kubernetes version for the dev EKS cluster."
  type        = string
  default     = "1.29"
}

variable "cost_guardian_version" {
  description = "Helm chart version of Cost Guardian to deploy. Defaults to latest."
  type        = string
  default     = "0.3.0"
}
