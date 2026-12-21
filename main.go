package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/poolfuse/terraform-provider-poolfuse/internal/provider"
)

var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "Serve a provider for debugger attachment")
	flag.Parse()
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address:         "registry.terraform.io/poolfuse/poolfuse",
		Debug:           *debug,
		ProtocolVersion: 6,
	})
	if err != nil {
		log.Fatal(err)
	}
}
