variable "state_passphrase" {
  description = "Phrase de passe de chiffrement de l'état (TF_VAR_state_passphrase, lue depuis ~/.jazo/lab/state-passphrase)."
  type        = string
  sensitive   = true

  validation {
    condition     = length(var.state_passphrase) >= 16
    error_message = "La phrase de passe doit compter au moins 16 caractères."
  }
}

variable "region" {
  description = "Région Scaleway du projet et du bucket d'état."
  type        = string
  default     = "fr-par"
}

variable "project_name" {
  description = "Nom du projet Scaleway dédié au lab."
  type        = string
  default     = "jazo-lab"
}

variable "dns_project_id" {
  description = "Projet qui porte la zone DNS parente (jazo-groupe.fr). Vide : projet par défaut de la clé personnelle."
  type        = string
  default     = ""
}

variable "credentials_file" {
  description = "Fichier où écrire la clé API de l'application jazo-lab (0600, poste local uniquement)."
  type        = string
  default     = "~/.jazo/lab/app-credentials"
}

variable "dns_credentials_file" {
  description = "Fichier où écrire la clé API de l'application jazo-lab-dns (0600, copiée dans le Secret cert-manager/scaleway-dns)."
  type        = string
  default     = "~/.jazo/lab/dns-credentials"
}

variable "pull_credentials_file" {
  description = "Fichier où écrire la clé API de l'application jazo-lab-pull (0600, copiée dans les Secrets jazo-registry)."
  type        = string
  default     = "~/.jazo/lab/pull-credentials"
}
