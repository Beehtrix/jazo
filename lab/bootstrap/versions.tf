terraform {
  required_version = ">= 1.12.0"

  required_providers {
    scaleway = {
      source  = "scaleway/scaleway"
      version = "2.91.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.7.2"
    }
    local = {
      source  = "hashicorp/local"
      version = "2.5.3"
    }
  }

  # Local state outside the repository: the Makefile passes
  # -backend-config=path=$HOME/.jazo/lab/bootstrap.tfstate.
  backend "local" {}

  # The state holds the application API key: it is always encrypted with the
  # passphrase of ~/.jazo/lab/state-passphrase (TF_VAR_state_passphrase).
  encryption {
    key_provider "pbkdf2" "passphrase" {
      passphrase = var.state_passphrase
    }
    method "aes_gcm" "state" {
      keys = key_provider.pbkdf2.passphrase
    }
    state {
      method   = method.aes_gcm.state
      enforced = true
    }
    plan {
      method   = method.aes_gcm.state
      enforced = true
    }
  }
}

# Personal key of the operator (SCW_ACCESS_KEY, SCW_SECRET_KEY,
# SCW_DEFAULT_ORGANIZATION_ID, SCW_DEFAULT_PROJECT_ID exported by the Makefile).
provider "scaleway" {
  region = var.region
}
