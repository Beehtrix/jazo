variable "state_passphrase" {
  description = "Phrase de passe de chiffrement de l'état (TF_VAR_state_passphrase)."
  type        = string
  sensitive   = true

  validation {
    condition     = length(var.state_passphrase) >= 16
    error_message = "La phrase de passe doit compter au moins 16 caractères."
  }
}

variable "name" {
  description = "Préfixe des ressources du lab."
  type        = string
  default     = "jazo-lab"
}

variable "region" {
  description = "Région Scaleway (cluster, réseau privé, registre)."
  type        = string
  default     = "fr-par"
}

variable "zone" {
  description = "Zone Scaleway des nœuds et de l'IP du load balancer."
  type        = string
  default     = "fr-par-2"
}

variable "kubernetes_version" {
  description = "Version Kapsule."
  type        = string
  default     = "1.37.1"
}

variable "cpu_node_type" {
  description = "Type des nœuds du pool CPU (amd64)."
  type        = string
  default     = "POP2-2C-8G"
}

variable "cpu_pool_size" {
  description = "Nombre de nœuds du pool CPU (2 : un seul POP2-2C-8G ne loge pas la plateforme, voir docs/lab.md)."
  type        = number
  default     = 2
}

variable "cpu_root_volume_size_gb" {
  description = "Taille du disque système des nœuds CPU, en Go (le défaut du type, ~16 Go utiles, provoque DiskPressure depuis J2d)."
  type        = number
  default     = 50
}

variable "gpu_node_type" {
  description = "Type des nœuds du pool GPU."
  type        = string
  default     = "L4-1-24G"
}

variable "gpu_pool_size" {
  description = "Nombre de nœuds GPU : 0 au repos (make lab-gpu-off), 1 pendant une session GPU (make lab-gpu-on)."
  type        = number
  default     = 0

  validation {
    condition     = var.gpu_pool_size >= 0 && var.gpu_pool_size <= 2
    error_message = "gpu_pool_size doit valoir entre 0 et 2."
  }
}

variable "domain" {
  description = "Domaine de la plateforme. Vide : repli <ip>.sslip.io (HTTP-01)."
  type        = string
  default     = "lab.jazo-groupe.fr"
}

variable "parent_domain" {
  description = "Zone Scaleway DNS existante qui porte var.domain."
  type        = string
  default     = "jazo-groupe.fr"
}

variable "dns_project_id" {
  description = "Projet de la zone parente (sortie dns_project_id de lab/bootstrap). Vide : projet de la clé."
  type        = string
  default     = ""
}

variable "tls_issuer" {
  description = "Issuer Let's Encrypt : staging ou prod."
  type        = string
  default     = "staging"

  validation {
    condition     = contains(["staging", "prod"], var.tls_issuer)
    error_message = "tls_issuer vaut staging ou prod."
  }
}

variable "tls_mode" {
  description = "Défi ACME : dns01 ou http01. Vide : dns01 quand domain est défini, sinon http01."
  type        = string
  default     = ""

  validation {
    condition     = contains(["", "dns01", "http01"], var.tls_mode)
    error_message = "tls_mode vaut dns01, http01 ou vide."
  }
}

variable "acme_email" {
  description = "Adresse du compte ACME Let's Encrypt (tls.acmeEmail de jazo.yaml)."
  type        = string
  default     = "admin@jazo-groupe.fr"

  validation {
    condition     = can(regex("^[^@ ]+@[^@ ]+$", var.acme_email))
    error_message = "acme_email doit être une adresse e-mail."
  }
}

variable "lb_source_ranges" {
  description = "CIDR autorisés sur le load balancer (loadBalancerSourceRanges de jazo.yaml, ACL Scaleway). Restreindre à son IP en DNS-01 ; HTTP-01 exige 0.0.0.0/0 (Let's Encrypt)."
  type        = list(string)
  default     = ["0.0.0.0/0"]

  validation {
    condition     = length(var.lb_source_ranges) > 0 && alltrue([for r in var.lb_source_ranges : can(cidrhost(r, 0))])
    error_message = "lb_source_ranges : liste non vide de blocs CIDR (exemple : [\"203.0.113.7/32\"])."
  }
}

variable "out_dir" {
  description = "Répertoire des fichiers générés (kubeconfig, jazo.yaml), ignoré par Git."
  type        = string
  default     = "../out"
}
