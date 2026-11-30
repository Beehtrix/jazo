output "project_id" {
  description = "Identifiant du projet jazo-lab."
  value       = scaleway_account_project.lab.id
}

output "state_bucket" {
  description = "Bucket de l'état de lab/main."
  value       = scaleway_object_bucket.state.name
}

output "application_id" {
  description = "Application IAM utilisée par lab/main."
  value       = scaleway_iam_application.lab.id
}

output "credentials_file" {
  description = "Fichier de la clé API de l'application (0600)."
  value       = local_sensitive_file.credentials.filename
}

output "dns_credentials_file" {
  description = "Fichier de la clé DNS-01 (application jazo-lab-dns, 0600)."
  value       = local_sensitive_file.dns_credentials.filename
}

output "pull_credentials_file" {
  description = "Fichier de la clé de tirage du registre (application jazo-lab-pull, 0600)."
  value       = local_sensitive_file.pull_credentials.filename
}

output "api_key" {
  description = "Clé API de l'application (sensible ; aussi écrite dans credentials_file)."
  sensitive   = true
  value = {
    access_key = scaleway_iam_api_key.lab.access_key
    secret_key = scaleway_iam_api_key.lab.secret_key
  }
}

output "dns_project_id" {
  description = "Projet qui porte la zone DNS parente (passé à lab/main par le Makefile)."
  value       = local.dns_project_id
}
