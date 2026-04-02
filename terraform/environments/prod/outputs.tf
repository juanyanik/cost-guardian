# terraform/environments/prod/outputs.tf

output "cluster_name" {
  description = "EKS cluster name."
  value       = module.eks.cluster_name
}

output "cluster_endpoint" {
  description = "API server endpoint for the production cluster."
  value       = module.eks.cluster_endpoint
  sensitive   = true
}

output "configure_kubectl" {
  description = "Run this command to configure kubectl for the production cluster."
  value       = "aws eks update-kubeconfig --region us-east-1 --name ${module.eks.cluster_name}"
}

output "cost_guardian_irsa_role_arn" {
  description = "IRSA role ARN used by the Cost Guardian operator."
  value       = aws_iam_role.cost_guardian.arn
}

output "oidc_provider_arn" {
  description = "ARN of the OIDC provider — needed for creating additional IRSA roles."
  value       = module.eks.oidc_provider_arn
}
