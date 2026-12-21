package provider

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// The public surface is poolfuse_* (DECISIONS.md §0.2). The legacy monovps_*
// names stay registered as aliases, so both addresses must exist, must share
// one schema, and a full acceptance run must pass under the new name.

func TestProviderTypeNameIsPoolFuse(t *testing.T) {
	var resp provider.MetadataResponse
	New("test")().Metadata(context.Background(), provider.MetadataRequest{}, &resp)
	if resp.TypeName != "poolfuse" {
		t.Fatalf("provider type name = %q, want poolfuse", resp.TypeName)
	}
}

// TestLegacyAliasesMirrorCanonicalTypes pins that every registered type is
// either canonical (poolfuse_*) or the legacy alias of one, that both exist,
// and that the alias advertises the same schema as its canonical twin.
func TestLegacyAliasesMirrorCanonicalTypes(t *testing.T) {
	p := New("test")()
	servers, err := providerserver.NewProtocol6WithError(p)()
	if err != nil {
		t.Fatalf("provider server: %v", err)
	}
	schemas, err := servers.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("schema: %v", err)
	}

	for name := range schemas.ResourceSchemas {
		if !strings.HasPrefix(name, providerTypeName+"_") && !strings.HasPrefix(name, legacyProviderAlias+"_") {
			t.Errorf("resource %q has an unexpected provider prefix", name)
		}
	}
	for _, canonical := range []string{"poolfuse_server", "poolfuse_ssh_key", "poolfuse_byok_credential", "poolfuse_byok_server", "poolfuse_byok_lease"} {
		if _, ok := schemas.ResourceSchemas[canonical]; !ok {
			t.Errorf("canonical resource %q is not registered", canonical)
		}
	}
	for _, canonical := range []string{"poolfuse_plans", "poolfuse_locations", "poolfuse_images", "poolfuse_server", "poolfuse_byok_credentials", "poolfuse_byok_placement"} {
		if _, ok := schemas.DataSourceSchemas[canonical]; !ok {
			t.Errorf("canonical data source %q is not registered", canonical)
		}
	}
	for name := range schemas.DataSourceSchemas {
		if !strings.HasPrefix(name, providerTypeName+"_") && !strings.HasPrefix(name, legacyProviderAlias+"_") {
			t.Errorf("data source %q has an unexpected provider prefix", name)
		}
	}

	registered := map[string]bool{}
	for _, factory := range p.Resources(context.Background()) {
		var resp resource.MetadataResponse
		factory().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: providerTypeName}, &resp)
		registered[resp.TypeName] = true
	}
	for _, factory := range p.DataSources(context.Background()) {
		var resp datasource.MetadataResponse
		factory().Metadata(context.Background(), datasource.MetadataRequest{ProviderTypeName: providerTypeName}, &resp)
		registered[resp.TypeName] = true
	}

	aliases := 0
	for name := range registered {
		if !strings.HasPrefix(name, legacyProviderAlias+"_") {
			continue
		}
		aliases++
		canonical := providerTypeName + strings.TrimPrefix(name, legacyProviderAlias)
		if !registered[canonical] {
			t.Errorf("legacy type %s has no canonical twin %s", name, canonical)
			continue
		}
		canonicalSchema, okCanonical := schemas.ResourceSchemas[canonical]
		aliasSchema, okAlias := schemas.ResourceSchemas[name]
		if okCanonical != okAlias {
			t.Errorf("%s and %s differ in kind", name, canonical)
			continue
		}
		if okCanonical && !reflect.DeepEqual(canonicalSchema, aliasSchema) {
			t.Errorf("%s and %s advertise different schemas", name, canonical)
		}
	}
	if aliases == 0 {
		t.Fatal("no legacy monovps_* alias is registered")
	}
}

const poolfuseHeader = `
terraform {
  required_providers {
    poolfuse = { source = "registry.terraform.io/poolfuse/poolfuse" }
  }
}
provider "poolfuse" {}
`

const poolfuseSSHKey = `
resource "poolfuse_ssh_key" "test" {
  name       = "test"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAPVvGL0zqJO3MKKrSStzWOCL9tgKUYIVrXUZmhXQ2MA test"
}
`

const poolfuseServer = `
resource "poolfuse_server" "test" {
  provider_key = "upstream"
  plan         = "small"
  location     = "global:US:city"
  image        = "ubuntu:24.04"
  hostname     = "test-server"
  accept_quote = true
  labels       = { env = "poolfuse" }
  ssh_key_ids  = [poolfuse_ssh_key.test.id]
}
`

const poolfuseDataSources = `
data "poolfuse_plans" "test" {
  provider_key  = "upstream"
  location      = "global:US:city"
  min_cpu       = 1
  min_memory_mb = 512
}
data "poolfuse_locations" "test" {
  country_code = "US"
}
data "poolfuse_images" "test" {
  provider_key = "upstream"
  type         = "os"
}
data "poolfuse_server" "test" {
  id = poolfuse_server.test.id
}
`

// TestAccPoolFuseLifecycle runs the managed-server lifecycle entirely under the
// poolfuse_* names against the in-process fake API.
func TestAccPoolFuseLifecycle(t *testing.T) {
	startFakeAPI(t)
	const address = "poolfuse_server.test"
	t.Setenv(tfresource.EnvTfAccProviderNamespace, "poolfuse")
	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){
			"poolfuse": providerserver.NewProtocol6WithError(New("test")()),
		},
		Steps: []tfresource.TestStep{
			{
				Config: poolfuseHeader + poolfuseSSHKey + poolfuseServer + poolfuseDataSources,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue(address, tfjsonpath.New("quoted_hourly_price_micros"), knownvalue.Int64Exact(12000)),
				}},
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr(address, "id", "server-1"),
					tfresource.TestCheckResourceAttr(address, "status", "running"),
					tfresource.TestCheckResourceAttr(address, "labels.env", "poolfuse"),
					tfresource.TestCheckResourceAttr("poolfuse_ssh_key.test", "fingerprint", "SHA256:fake"),
					tfresource.TestCheckResourceAttr("data.poolfuse_server.test", "id", "server-1"),
					tfresource.TestCheckResourceAttr("data.poolfuse_plans.test", "plans.0.locations.0.image_codes.0", "ubuntu:24.04"),
					tfresource.TestCheckResourceAttr("data.poolfuse_locations.test", "locations.0.country_code", "US"),
					tfresource.TestCheckResourceAttr("data.poolfuse_images.test", "images.#", "2"),
				),
			},
			{
				// Destroy on teardown proves the poolfuse_* delete path too.
				Config:   poolfuseHeader + poolfuseSSHKey + poolfuseServer + poolfuseDataSources,
				PlanOnly: true,
			},
		},
	})
}
