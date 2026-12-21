# max_usd is the per-lease dollar ceiling: a decimal string with up to 10 whole
# digits and at most 6 fractional digits, because the API stores the amount as
# integer micro-dollars. The plan must carry it through verbatim, because the
# configured amount is recorded as written.
#
# Malformed ceilings ("", "0.5 USD", "1e3", "-1.00", 11 whole digits, 19
# fractional digits) and a finer-than-micro-dollar amount ("0.1234567") are
# pinned by internal/provider/lease_validation_test.go for the reason described
# in ttl.tftest.hcl.

variables {
  ssh_public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOfflineFixtureKeyForTerraformTests offline@test"
}

run "smallest_decimal" {
  command = plan

  variables {
    max_usd_probe = "0.000001"
  }

  assert {
    condition     = poolfuse_byok_lease.probe.max_usd == "0.000001"
    error_message = "max_usd must keep all 6 micro-dollar digits."
  }
}

run "largest_decimal" {
  command = plan

  variables {
    max_usd_probe = "9999999999.123456"
  }

  assert {
    condition     = poolfuse_byok_lease.probe.max_usd == "9999999999.123456"
    error_message = "max_usd must keep 10 whole digits and 6 fractional digits."
  }
}

run "whole_number" {
  command = plan

  variables {
    max_usd_probe = "2"
  }

  assert {
    condition     = poolfuse_byok_lease.probe.max_usd == "2"
    error_message = "A whole-number ceiling is a valid decimal string."
  }
}

run "leaves_the_ceiling_optional" {
  command = plan

  # max_usd is optional: without it the key's enforced budget applies. The
  # canonical block in this module sets the smallest ceiling, so this run proves
  # both spellings plan together.
  assert {
    condition     = poolfuse_byok_lease.canonical.max_usd == "0.000001"
    error_message = "A configured ceiling must not be rewritten by the plan."
  }
}
