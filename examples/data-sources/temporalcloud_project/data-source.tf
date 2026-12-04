terraform {
  required_providers {
    temporalcloud = {
      source = "temporalio/temporalcloud"
    }
  }
}

provider "temporalcloud" {

}

variable "project_id" {
  description = "The ID of a Project managed elsewhere, such as in another Terraform module or workspace."
  type        = string
}

data "temporalcloud_project" "payments" {
  id = var.project_id
}

resource "temporalcloud_namespace" "payments" {
  name           = "payments"
  regions        = ["aws-us-west-2"]
  api_key_auth   = true
  retention_days = 14
  project_id     = data.temporalcloud_project.payments.id
}

output "project" {
  value = data.temporalcloud_project.payments
}
