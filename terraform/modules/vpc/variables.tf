# terraform/modules/vpc/variables.tf

variable "name" {
  description = "Name prefix for all VPC resources. Should match the EKS cluster name."
  type        = string
}

variable "cidr" {
  description = "CIDR block for the VPC. /16 gives 65,536 IPs — plenty for most clusters."
  type        = string
  default     = "10.0.0.0/16"
}

variable "availability_zones" {
  description = "List of AWS availability zones to span. Should be at least 2 for HA."
  type        = list(string)
}

variable "public_subnets" {
  description = "CIDR blocks for public subnets (one per AZ). Used for load balancers and NAT gateways."
  type        = list(string)
}

variable "private_subnets" {
  description = "CIDR blocks for private subnets (one per AZ). Used for EKS worker nodes."
  type        = list(string)
}

variable "enable_nat_gateway" {
  description = "Whether to create NAT gateways for private subnet internet access."
  type        = bool
  default     = true
}

variable "single_nat_gateway" {
  description = <<-EOT
    Use a single NAT gateway instead of one per AZ.
    Saves ~$45/month per AZ but loses AZ-level resilience for egress traffic.
    Acceptable in dev; not recommended for prod.
  EOT
  type        = bool
  default     = false
}

variable "tags" {
  description = "Tags to apply to all VPC resources."
  type        = map(string)
  default     = {}
}
