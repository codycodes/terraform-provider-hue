// Package certs embeds the Hue Bridge root certificate authorities, so the
// provider can verify a bridge without any certificate configuration.
package certs

import _ "embed"

// HueRootCAs holds both Hue root CAs in PEM form. See hue-root-ca.pem for
// where they come from and their fingerprints.
//
//go:embed hue-root-ca.pem
var HueRootCAs string
