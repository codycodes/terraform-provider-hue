// Command terraform-provider-hue is a Terraform provider for the power-on
// behaviour of Philips Hue lights.
//
// Terraform never imports this code. It starts this binary as a child process
// and talks to it over gRPC; providerserver.Serve implements that server.
package main

// Regenerate docs/ from the schema, examples/ and templates/ with `go generate`.
//go:generate go tool tfplugindocs generate --provider-name hue

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/codycodes/terraform-provider-hue/internal/provider"
)

// version is overwritten at release time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run so a debugger such as delve can attach")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		// Address is how configurations refer to this provider in required_providers.
		Address: "registry.terraform.io/codycodes/hue",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
