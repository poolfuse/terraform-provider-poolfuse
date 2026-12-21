# creation_token is optional. The provider generates one and keeps it in
# Terraform private state, so resource blocks never have to write one; a written
# token wins for backwards compatibility and seeds the idempotency keys.
#
# Generation, private-state stability across plans and applies, and reuse after a
# failed create are pinned in internal/provider/ux_test.go and
# internal/provider/byok_test.go. A plan here cannot assert the generated value:
# at create time the attribute is intentionally unknown until the single Create
# call mints it, which a `terraform test` assertion cannot compare (an unknown
# condition fails the run). The optionality itself is what this suite pins.

variables {
  ssh_public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOfflineFixtureKeyForTerraformTests offline@test"
}

run "written_token_is_kept" {
  command = plan

  assert {
    condition     = poolfuse_byok_lease.canonical.creation_token == "lease-contract-2026"
    error_message = "A creation_token written in HCL must pass through unchanged."
  }
}

run "written_token_is_stable_across_plans" {
  command = plan

  assert {
    condition     = poolfuse_byok_lease.canonical.creation_token == "lease-contract-2026"
    error_message = "Planning twice must not rewrite a written creation_token."
  }
}

run "configuration_without_a_token_still_plans" {
  command = plan

  # `native` and `probe` in this module write no creation_token. Reaching the
  # assertions at all is the contract: a missing token must never fail a plan or
  # force a replacement.
  assert {
    condition     = poolfuse_byok_lease.native.plan_id == "cpx22"
    error_message = "A lease without a written creation_token must still plan normally."
  }

  assert {
    condition     = poolfuse_byok_lease.probe.plan_id == "t3.medium"
    error_message = "A lease without a written creation_token must still plan normally."
  }
}
