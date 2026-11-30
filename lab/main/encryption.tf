# The state holds the kubeconfig: it is encrypted client-side before it
# reaches the bucket (passphrase of ~/.jazo/lab/state-passphrase, exported as
# TF_VAR_state_passphrase by the Makefile).
terraform {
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
