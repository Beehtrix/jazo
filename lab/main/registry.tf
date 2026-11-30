resource "scaleway_registry_namespace" "lab" {
  name        = var.name
  description = "Images du lab JAZO (plateforme et opérateur)."
  region      = var.region
  is_public   = false
}
