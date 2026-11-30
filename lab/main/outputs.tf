resource "local_sensitive_file" "kubeconfig" {
  filename             = abspath("${path.module}/${var.out_dir}/kubeconfig")
  file_permission      = "0600"
  directory_permission = "0700"
  content              = scaleway_k8s_cluster.lab.kubeconfig[0].config_file
}

resource "local_sensitive_file" "jazo_config" {
  filename             = abspath("${path.module}/${var.out_dir}/jazo.yaml")
  file_permission      = "0600"
  directory_permission = "0700"
  content = templatefile("${path.module}/jazo.cloud.yaml.tftpl", {
    domain           = local.domain
    kubeconfig       = local_sensitive_file.kubeconfig.filename
    registry         = scaleway_registry_namespace.lab.endpoint
    lb_ip            = scaleway_lb_ip.lab.ip_address
    zone             = scaleway_lb_ip.lab.zone
    lb_source_ranges = var.lb_source_ranges
    tls_issuer       = var.tls_issuer
    tls_mode         = local.tls_mode
    acme_email       = var.acme_email
  })
}

output "kubeconfig_path" {
  description = "Kubeconfig du cluster (0600, ignoré par Git)."
  value       = local_sensitive_file.kubeconfig.filename
}

output "lb_ip" {
  description = "IP flexible réservée pour le load balancer d'envoy-gateway."
  value       = scaleway_lb_ip.lab.ip_address
}

output "zone" {
  description = "Zone de l'IP réservée, donc du load balancer (loadBalancerZone de jazo.yaml)."
  value       = scaleway_lb_ip.lab.zone
}

output "domain" {
  description = "Domaine de la plateforme (var.domain, sinon <lb_ip>.sslip.io)."
  value       = local.domain
}

output "tls_mode" {
  description = "Défi ACME retenu (dns01 ou http01)."
  value       = local.tls_mode
}

output "registry_endpoint" {
  description = "Espace du registre (rg.fr-par.scw.cloud/jazo-lab)."
  value       = scaleway_registry_namespace.lab.endpoint
}

output "jazo_config_path" {
  description = "jazo.yaml du lab (0600, ignoré par Git)."
  value       = local_sensitive_file.jazo_config.filename
}

output "cluster_id" {
  description = "Identifiant du cluster Kapsule."
  value       = scaleway_k8s_cluster.lab.id
}
