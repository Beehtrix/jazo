# State on the Scaleway Object Storage bucket created by lab/bootstrap. The
# bucket name is passed at init time (-backend-config=bucket=...) and the
# credentials by AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (the application
# key), both set by the Makefile.
terraform {
  backend "s3" {
    key    = "lab/main.tfstate"
    region = "fr-par"

    endpoints = {
      s3 = "https://s3.fr-par.scw.cloud"
    }

    skip_credentials_validation = true
    skip_region_validation      = true
    skip_requesting_account_id  = true
    skip_metadata_api_check     = true
    skip_s3_checksum            = true
  }
}
