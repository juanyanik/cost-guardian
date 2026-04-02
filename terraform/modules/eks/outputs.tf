# terraform/modules/eks/outputs.tf

output "cluster_name" {
  description = "Name of the EKS cluster."
  value       = aws_eks_cluster.main.name
}

output "cluster_endpoint" {
  description = "API server endpoint URL for the EKS cluster."
  value       = aws_eks_cluster.main.endpoint
}

output "cluster_ca_certificate" {
  description = "Base64-encoded certificate authority data for the cluster."
  value       = aws_eks_cluster.main.certificate_authority[0].data
  sensitive   = true
}

output "cluster_version" {
  description = "Kubernetes version running on the cluster."
  value       = aws_eks_cluster.main.version
}

output "oidc_provider_arn" {
  description = "ARN of the IAM OIDC provider — used to create IRSA trust policies."
  value       = aws_iam_openid_connect_provider.eks.arn
}

output "oidc_issuer_url" {
  description = "OIDC issuer URL without the https:// prefix — used in IAM condition keys."
  value       = trimprefix(aws_eks_cluster.main.identity[0].oidc[0].issuer, "https://")
}

output "node_role_arn" {
  description = "ARN of the IAM role attached to worker nodes."
  value       = aws_iam_role.node.arn
}

output "system_node_group_name" {
  description = "Name of the system managed node group."
  value       = aws_eks_node_group.system.node_group_name
}

output "app_node_group_name" {
  description = "Name of the application managed node group."
  value       = aws_eks_node_group.app.node_group_name
}

output "cluster_security_group_id" {
  description = "ID of the security group attached to the EKS cluster API endpoint."
  value       = aws_security_group.cluster.id
}

output "cloudwatch_log_group_name" {
  description = "Name of the CloudWatch log group receiving EKS control plane logs."
  value       = aws_cloudwatch_log_group.eks.name
}
