# Bootstrap of the Scaleway lab, applied once with the personal key: a
# dedicated project, three IAM applications with their API keys, and the
# bucket of the lab/main state.
#
#   jazo-lab       OpenTofu of lab/main and image pushes, from this machine
#                  only (project jazo-lab, plus DNS of the parent zone for the
#                  lab records): ~/.jazo/lab/app-credentials.
#   jazo-lab-dns   DNS-01 webhook of cert-manager, in the cluster: DNS of the
#                  parent zone only: ~/.jazo/lab/dns-credentials.
#   jazo-lab-pull  registry pulls (Flux, operator), in the cluster: registry
#                  read-only on project jazo-lab: ~/.jazo/lab/pull-credentials.

# Default project of the personal key: holds the zone jazo-groupe.fr.
data "scaleway_account_project" "default" {}

locals {
  dns_project_id = var.dns_project_id != "" ? var.dns_project_id : data.scaleway_account_project.default.id
}

resource "scaleway_account_project" "lab" {
  name        = var.project_name
  description = "Lab JAZO (Kapsule, registre, LB) : toujours éteindre après usage."
}

resource "scaleway_iam_application" "lab" {
  name        = var.project_name
  description = "Clé OpenTofu de lab/main et des poussées d'images, poste local uniquement (projet ${var.project_name}, plus DNS de la zone parente)."
}

resource "scaleway_iam_policy" "lab" {
  name           = var.project_name
  description    = "Droits de l'application ${var.project_name}."
  application_id = scaleway_iam_application.lab.id

  rule {
    project_ids = [scaleway_account_project.lab.id]
    permission_set_names = [
      "BlockStorageFullAccess",
      "ContainerRegistryFullAccess",
      "IPAMFullAccess",
      "InstancesFullAccess",
      "KubernetesFullAccess",
      "LoadBalancersFullAccess",
      "ObjectStorageFullAccess",
      "PrivateNetworksFullAccess",
      "VPCFullAccess",
    ]
  }

  rule {
    project_ids          = [local.dns_project_id]
    permission_set_names = ["DomainsDNSFullAccess"]
  }
}

resource "scaleway_iam_api_key" "lab" {
  application_id     = scaleway_iam_application.lab.id
  default_project_id = scaleway_account_project.lab.id
  description        = "OpenTofu lab/main (rotation : make lab-rotate-key)."
}

# DNS-01 key of cert-manager (Secret cert-manager/scaleway-dns): records of
# the parent zone only, nothing in project jazo-lab.
resource "scaleway_iam_application" "dns" {
  name        = "${var.project_name}-dns"
  description = "Clé du webhook DNS-01 de cert-manager (dans le cluster) : DNS de la zone parente uniquement."
}

resource "scaleway_iam_policy" "dns" {
  name           = "${var.project_name}-dns"
  description    = "Droits de l'application ${var.project_name}-dns."
  application_id = scaleway_iam_application.dns.id

  rule {
    project_ids          = [local.dns_project_id]
    permission_set_names = ["DomainsDNSFullAccess"]
  }
}

resource "scaleway_iam_api_key" "dns" {
  application_id     = scaleway_iam_application.dns.id
  default_project_id = local.dns_project_id
  description        = "Webhook DNS-01 du lab (rotation : make lab-rotate-key)."
}

# Pull key of the registry (Secrets jazo-registry of flux-system and
# jazo-product): read-only on the registry of project jazo-lab.
resource "scaleway_iam_application" "pull" {
  name        = "${var.project_name}-pull"
  description = "Clé de tirage du registre (dans le cluster) : registre ${var.project_name} en lecture seule."
}

resource "scaleway_iam_policy" "pull" {
  name           = "${var.project_name}-pull"
  description    = "Droits de l'application ${var.project_name}-pull."
  application_id = scaleway_iam_application.pull.id

  rule {
    project_ids          = [scaleway_account_project.lab.id]
    permission_set_names = ["ContainerRegistryReadOnly"]
  }
}

resource "scaleway_iam_api_key" "pull" {
  application_id     = scaleway_iam_application.pull.id
  default_project_id = scaleway_account_project.lab.id
  description        = "Tirage du registre du lab (rotation : make lab-rotate-key)."
}

# Bucket names are global: a short random suffix avoids collisions.
resource "random_id" "bucket" {
  byte_length = 3
}

resource "scaleway_object_bucket" "state" {
  name       = "${var.project_name}-tfstate-${random_id.bucket.hex}"
  project_id = scaleway_account_project.lab.id
  region     = var.region
  # The versioned bucket is never empty (state versions): lab-destroy-all,
  # which asks for confirmation, must be able to remove it.
  force_destroy = true

  versioning {
    enabled = true
  }
}

resource "local_sensitive_file" "credentials" {
  filename             = pathexpand(var.credentials_file)
  file_permission      = "0600"
  directory_permission = "0700"
  content              = <<-EOT
    SCW_ACCESS_KEY=${scaleway_iam_api_key.lab.access_key}
    SCW_SECRET_KEY=${scaleway_iam_api_key.lab.secret_key}
    SCW_DEFAULT_PROJECT_ID=${scaleway_account_project.lab.id}
  EOT
}

resource "local_sensitive_file" "dns_credentials" {
  filename             = pathexpand(var.dns_credentials_file)
  file_permission      = "0600"
  directory_permission = "0700"
  content              = <<-EOT
    SCW_ACCESS_KEY=${scaleway_iam_api_key.dns.access_key}
    SCW_SECRET_KEY=${scaleway_iam_api_key.dns.secret_key}
    SCW_DEFAULT_PROJECT_ID=${local.dns_project_id}
  EOT
}

resource "local_sensitive_file" "pull_credentials" {
  filename             = pathexpand(var.pull_credentials_file)
  file_permission      = "0600"
  directory_permission = "0700"
  content              = <<-EOT
    SCW_ACCESS_KEY=${scaleway_iam_api_key.pull.access_key}
    SCW_SECRET_KEY=${scaleway_iam_api_key.pull.secret_key}
    SCW_DEFAULT_PROJECT_ID=${scaleway_account_project.lab.id}
  EOT
}
