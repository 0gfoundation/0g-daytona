/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

// 0G: automatic deactivation of unused snapshots can be switched off.

/**
 * Parses SNAPSHOT_DEACTIVATION_ENABLED. Unset or blank keeps Daytona's
 * behaviour; "false" switches the deactivation cron off. Anything else stops
 * the API at startup, so a typo cannot leave deactivation on unnoticed.
 *
 * A switch, not a deployment-wide timeout: every organization has its own
 * timeout (organization.snapshot_deactivation_timeout_minutes is NOT NULL,
 * default 14 days), so a fallback timeout would never be read.
 */
export function parseSnapshotDeactivationEnabled(raw: string | undefined): boolean {
  const value = (raw ?? '').trim().toLowerCase()
  if (value === '' || value === 'true') {
    return true
  }
  if (value === 'false') {
    return false
  }
  throw new Error(`SNAPSHOT_DEACTIVATION_ENABLED must be "true" or "false", got "${raw}"`)
}
