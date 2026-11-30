terraform {
  required_version = ">= 1.12.0"

  required_providers {
    scaleway = {
      source  = "scaleway/scaleway"
      version = "2.91.0"
    }
    local = {
      source  = "hashicorp/local"
      version = "2.5.3"
    }
  }
}

# Application key of lab/bootstrap (SCW_ACCESS_KEY, SCW_SECRET_KEY,
# SCW_DEFAULT_PROJECT_ID sourced from ~/.jazo/lab/app-credentials).
provider "scaleway" {
  region = var.region
  zone   = var.zone
}
