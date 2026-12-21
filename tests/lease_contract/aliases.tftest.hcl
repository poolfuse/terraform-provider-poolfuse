# Native attribute aliases resolve to the canonical attributes at plan time, so
# an hcloud_server or digitalocean_droplet block drops in unchanged.

variables {
  ssh_public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOfflineFixtureKeyForTerraformTests offline@test"
}

run "native_aliases_resolve" {
  command = plan

  assert {
    condition     = poolfuse_byok_lease.native.plan_id == "cpx22"
    error_message = "server_type must resolve to plan_id."
  }

  assert {
    condition     = poolfuse_byok_lease.native.image_id == "debian-13"
    error_message = "image must resolve to image_id."
  }

  assert {
    condition     = poolfuse_byok_lease.native.region == "fsn1"
    error_message = "location must resolve to region."
  }

  assert {
    condition     = poolfuse_byok_lease.native.hostname == "contract-drop-in"
    error_message = "name must resolve to hostname."
  }

  assert {
    condition     = poolfuse_byok_lease.native.ssh_public_keys[0] == var.ssh_public_key
    error_message = "ssh_keys must resolve to ssh_public_keys."
  }

  assert {
    condition     = poolfuse_byok_lease.native.ttl_seconds == 10800
    error_message = "ttl = \"3h\" must resolve to 10800 seconds."
  }

  assert {
    condition     = poolfuse_byok_lease.native.user_data == "#cloud-config\n"
    error_message = "user_data must pass through unchanged."
  }

  assert {
    condition     = poolfuse_byok_lease.native.labels["environment"] == "test"
    error_message = "labels must pass through unchanged."
  }
}

run "canonical_attributes_are_kept" {
  command = plan

  assert {
    condition     = poolfuse_byok_lease.canonical.plan_id == "cx22" && poolfuse_byok_lease.canonical.image_id == "ubuntu-24.04" && poolfuse_byok_lease.canonical.region == "fsn1"
    error_message = "Canonical placement attributes must pass through unchanged."
  }

  assert {
    condition     = poolfuse_byok_lease.canonical.hostname == "contract-canonical"
    error_message = "hostname must pass through unchanged."
  }

  assert {
    condition     = poolfuse_byok_lease.canonical.ttl_seconds == 3600
    error_message = "ttl_seconds must pass through unchanged."
  }
}

run "native_cloud_slugs_pass_through" {
  command = plan

  # The provider resolves these slugs against the catalog at create time; the
  # plan must never rewrite or validate them away, because the same block has to
  # work for providers PoolFuse adds later.
  assert {
    condition     = poolfuse_byok_lease.probe.plan_id == "t3.medium"
    error_message = "A native plan slug (t3.medium) must pass through unchanged."
  }

  assert {
    condition     = poolfuse_byok_lease.probe.image_id == "debian-12"
    error_message = "A native image slug must pass through unchanged."
  }
}
