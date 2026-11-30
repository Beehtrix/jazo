# Flexible IP reserved for the load balancer of the envoy-gateway Service; its
# zone reaches the scw-loadbalancer-zone annotation through loadBalancerZone
# of jazo.yaml (JAZO_LB_ZONE). The
# cluster depends on it, so it is created before and destroyed after the
# cluster: the IP outlives the load balancer that delete_additional_resources
# removes with the cluster, and is only released once that LB is gone.
resource "scaleway_lb_ip" "lab" {
  zone = var.zone
  tags = ["jazo-lab"]
}

locals {
  use_domain = var.domain != ""
  domain     = local.use_domain ? var.domain : "${scaleway_lb_ip.lab.ip_address}.sslip.io"
  tls_mode   = var.tls_mode != "" ? var.tls_mode : (local.use_domain ? "dns01" : "http01")
  # Record names relative to the parent zone: lab.jazo-groupe.fr -> "lab".
  dns_name = local.use_domain ? trimsuffix(var.domain, ".${var.parent_domain}") : ""
}

resource "scaleway_domain_record" "apex" {
  count      = local.use_domain ? 1 : 0
  dns_zone   = var.parent_domain
  project_id = var.dns_project_id != "" ? var.dns_project_id : null
  name       = local.dns_name
  type       = "A"
  data       = scaleway_lb_ip.lab.ip_address
  ttl        = 300

  lifecycle {
    precondition {
      condition     = endswith(var.domain, ".${var.parent_domain}")
      error_message = "domain doit être un sous-domaine de parent_domain (zone Scaleway DNS existante)."
    }
  }
}

resource "scaleway_domain_record" "wildcard" {
  count      = local.use_domain ? 1 : 0
  dns_zone   = var.parent_domain
  project_id = var.dns_project_id != "" ? var.dns_project_id : null
  name       = "*.${local.dns_name}"
  type       = "A"
  data       = scaleway_lb_ip.lab.ip_address
  ttl        = 300

  lifecycle {
    precondition {
      condition     = endswith(var.domain, ".${var.parent_domain}")
      error_message = "domain doit être un sous-domaine de parent_domain (zone Scaleway DNS existante)."
    }
  }
}
