# Kapsule with the free mutualised control plane. delete_additional_resources
# removes the volumes and load balancers created from inside the cluster when
# it is destroyed, so that `make lab-destroy` leaves nothing billable.
resource "scaleway_k8s_cluster" "lab" {
  name                        = var.name
  type                        = "kapsule"
  version                     = var.kubernetes_version
  cni                         = "cilium"
  region                      = var.region
  private_network_id          = scaleway_vpc_private_network.lab.id
  delete_additional_resources = true
  tags                        = ["jazo-lab"]

  # The reserved IP is created before and destroyed after the cluster, so it
  # outlives the envoy-gateway load balancer that delete_additional_resources
  # removes with the cluster: the IP is detached when it is released.
  depends_on = [scaleway_lb_ip.lab]

  auto_upgrade {
    enable                        = false
    maintenance_window_start_hour = 3
    maintenance_window_day        = "sunday"
  }
}
