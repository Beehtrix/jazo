resource "scaleway_vpc_private_network" "lab" {
  name   = var.name
  region = var.region
  tags   = ["jazo-lab"]
}
