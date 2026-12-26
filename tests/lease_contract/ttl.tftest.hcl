# Lease lifetime contract: the API accepts 300 s (5 minutes) to 2592000 s
# (30 days), and the `ttl` duration spelling must land inside the same window.
#
# Rejections (ttl = "299s" or "721h") are pinned by
# internal/provider/lease_validation_test.go and the duration parser unit test in
# internal/provider/ux_test.go: Terraform's framework only lets `expect_failures`
# absorb diagnostics that carry a check-rule origin, and a provider validator
# diagnostic carries none, so a negative case here fails with "Missing expected
# failure" instead of passing.

variables {
  ssh_public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOfflineFixtureKeyForTerraformTests offline@test"
}

run "minimum_lifetime" {
  command = plan

  variables {
    ttl_probe = "5m"
  }

  assert {
    condition     = poolfuse_byok_lease.probe.ttl_seconds == 300
    error_message = "ttl = \"5m\" is the shortest accepted lifetime (300 seconds)."
  }
}

run "maximum_lifetime" {
  command = plan

  variables {
    ttl_probe = "720h"
  }

  assert {
    condition     = poolfuse_byok_lease.probe.ttl_seconds == 2592000
    error_message = "ttl = \"720h\" is the longest accepted lifetime (2592000 seconds)."
  }
}

run "compound_duration" {
  command = plan

  variables {
    ttl_probe = "1h30m"
  }

  assert {
    condition     = poolfuse_byok_lease.probe.ttl_seconds == 5400
    error_message = "ttl = \"1h30m\" must resolve to 5400 seconds."
  }
}

run "minutes_duration" {
  command = plan

  variables {
    ttl_probe = "90m"
  }

  assert {
    condition     = poolfuse_byok_lease.probe.ttl_seconds == 5400
    error_message = "ttl = \"90m\" must resolve to 5400 seconds."
  }
}
