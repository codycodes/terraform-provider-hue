# Settings can come from environment variables instead:
# HUE_BRIDGE_ADDRESS, HUE_APPLICATION_KEY, HUE_BRIDGE_ID, HUE_INSECURE_SKIP_VERIFY.
provider "hue" {
  bridge_address = "192.168.1.20"
  bridge_id      = "ecb5fafffe123456"
  ca_cert_pem    = file("${path.module}/hue-root-ca.pem")

  # Keep the key out of the configuration; set HUE_APPLICATION_KEY instead.
}
