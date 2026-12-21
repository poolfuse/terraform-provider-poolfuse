# Offline create/replace/destroy contract for poolfuse_byok_lease.
#
# The mock provider supplies every computed attribute, so the assertions below
# only cover what this module configures plus what the resource schema exposes.
# Provider-side behaviour that needs resolve/read logic (creation token
# generation, alias resolution, readiness waits, confirmed teardown) is pinned by
# the Go suites; see tests/README.md for the mapping.

mock_provider "poolfuse" {
  mock_resource "poolfuse_byok_lease" {
    defaults = {
      id                = "lease-offline-0001"
      provider_key      = "hetzner"
      state             = "running"
      server_id         = "server-offline-0001"
      ipv4              = "203.0.113.10"
      ipv6              = "2001:db8::10"
      expires_at        = "2027-01-01T12:00:00Z"
      absence_confirmed = false
      hourly_usd        = "0.0120"
      reserved_usd      = "0.1200"
      plan_slug         = "cpx22"
      image_slug        = "ubuntu-24.04"
      creation_token    = "mock-creation-token"
    }
  }
}

variables {
  ssh_public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOfflineFixtureKeyForTerraformTests offline@test"
}

run "plans_a_drop_in_lease" {
  command = plan

  assert {
    condition     = poolfuse_byok_lease.dev.cloud == "hetzner"
    error_message = "The drop-in shape must select the account's Hetzner connection by cloud name."
  }

  assert {
    condition     = poolfuse_byok_lease.dev.server_type == "cpx22" && poolfuse_byok_lease.dev.image == "ubuntu-24.04" && poolfuse_byok_lease.dev.location == "fsn1"
    error_message = "Native plan, image and location slugs must pass through unchanged."
  }

  assert {
    condition     = poolfuse_byok_lease.dev.ttl == "3h" && poolfuse_byok_lease.dev.max_usd == "0.50"
    error_message = "A duration ttl and a decimal max_usd must pass through unchanged."
  }

  assert {
    condition     = poolfuse_byok_lease.dev.ssh_keys[0] == var.ssh_public_key
    error_message = "ssh_keys must carry the operator key as configured."
  }
}

run "applies_the_lease" {
  command = apply

  assert {
    condition     = poolfuse_byok_lease.dev.id == "lease-offline-0001"
    error_message = "Apply must record the lease id."
  }

  assert {
    condition     = poolfuse_byok_lease.dev.state == "running"
    error_message = "The lease state must be exposed after create."
  }

  assert {
    condition     = poolfuse_byok_lease.dev.ipv4 == "203.0.113.10" && poolfuse_byok_lease.dev.expires_at == "2027-01-01T12:00:00Z"
    error_message = "The create result must expose the server address and the lease deadline."
  }

  assert {
    condition     = poolfuse_byok_lease.dev.hourly_usd == "0.0120" && poolfuse_byok_lease.dev.reserved_usd == "0.1200"
    error_message = "The reservation figures must be exposed as decimal strings."
  }

  assert {
    condition     = output.lease_ipv4 == "203.0.113.10"
    error_message = "The module output must expose the lease address."
  }
}

run "replans_without_changes" {
  command = plan

  # Plan on the state the previous run wrote: the configuration is unchanged, so
  # a replacement would show up as a new planned id. The provider's alias,
  # token and teardown semantics are pinned by the Go suites.
  assert {
    condition     = poolfuse_byok_lease.dev.id == "lease-offline-0001"
    error_message = "A replan must keep the recorded lease id."
  }

  assert {
    condition     = poolfuse_byok_lease.dev.creation_token != null
    error_message = "creation_token must always resolve to a value, never stay null after create."
  }
}
