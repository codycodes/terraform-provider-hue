# The provider trusts the Hue root CAs out of the box. Setting bridge_id also
# checks that the certificate belongs to your bridge.
# Each setting can come from an environment variable instead:
# HUE_BRIDGE_ADDRESS, HUE_APPLICATION_KEY, HUE_BRIDGE_ID, HUE_INSECURE_SKIP_VERIFY.
provider "hue" {
  bridge_address = "192.168.1.20"
  bridge_id      = "001788fffe0a1b2c"

  # Keep the key out of the configuration; set HUE_APPLICATION_KEY instead.
}
