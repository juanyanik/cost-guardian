# terraform/environments/dev/outputs.tf

output "cluster_name" {
  description = "EKS cluster name — use with: aws eks update-kubeconfig --name <value>"
  value       = module.eks.cluster_name
}

output "cluster_endpoint" {
  description = "API server endpoint for the dev cluster."
  value       = module.eks.cluster_endpoint
}

output "configure_kubectl" {
  description = "Run this command to configure kubectl for the dev cluster."
  value       = "aws eks update-kubeconfig --region ${var.aws_region} --name ${module.eks.cluster_name}"
}

output "cost_guardian_irsa_role_arn" {
  description = "IRSA role ARN used by the Cost Guardian operator."
  value       = aws_iam_role.cost_guardian.arn
}
