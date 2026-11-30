resource "scaleway_k8s_pool" "cpu" {
  cluster_id  = scaleway_k8s_cluster.lab.id
  name        = "cpu"
  node_type   = var.cpu_node_type
  zone        = var.zone
  region      = var.region
  size        = var.cpu_pool_size
  min_size    = var.cpu_pool_size
  max_size    = var.cpu_pool_size
  autoscaling = false
  autohealing = true
  # The default root disk of POP2-2C-8G (~16 GB usable for images) is too
  # small since J2d: Open WebUI (1.6 GB image), the embedding model and a
  # second database pushed both nodes into DiskPressure and evicted Keycloak,
  # LiteLLM and the databases (lab run of 11 Nov 2026).
  root_volume_size_in_gb = var.cpu_root_volume_size_gb
  tags                   = ["jazo-lab"]
}

# GPU pool: off by default (gpu_pool_size = 0, make lab-gpu-off). Kapsule
# refuses a pool of size 0 on a mutualised cluster ("a mutualized cluster
# cannot have less than 1 node"), so "off" means the pool does not exist. An
# L4 node forgotten on costs ~575 EUR/month.
resource "scaleway_k8s_pool" "gpu" {
  count = var.gpu_pool_size > 0 ? 1 : 0

  cluster_id             = scaleway_k8s_cluster.lab.id
  name                   = "gpu"
  node_type              = var.gpu_node_type
  zone                   = var.zone
  region                 = var.region
  size                   = var.gpu_pool_size
  min_size               = var.gpu_pool_size
  max_size               = var.gpu_pool_size
  autoscaling            = false
  autohealing            = true
  root_volume_size_in_gb = 100
  tags                   = ["jazo-lab", "gpu"]
}
