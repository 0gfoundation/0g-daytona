/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

// 0G: how long an unused snapshot stays active is configurable.

/** Daytona's timeout for organizations without their own: 14 days. */
export const DEFAULT_SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES = 14 * 24 * 60

/**
 * Parses SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES: the timeout, in minutes, for
 * organizations without their own. Unset or blank keeps Daytona's 14 days;
 * 0 leaves their snapshots active. Anything else that is not a whole number
 * of minutes stops the API at startup.
 */
export function parseSnapshotDeactivationTimeout(raw: string | undefined): number {
  if (raw === undefined || raw.trim() === '') {
    return DEFAULT_SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES
  }
  const value = raw.trim()
  if (!/^\d+$/.test(value) || !Number.isSafeInteger(Number(value))) {
    throw new Error(`SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES must be a whole number of minutes, got "${raw}"`)
  }
  return Number(value)
}

/**
 * The deactivation timeout as SQL over the joined `org` row. With a default of
 * 0, only organizations with their own timeout have one; the caller then
 * leaves out the others explicitly (`ownTimeoutOnly`) instead of relying on
 * comparisons with a NULL timeout being false.
 */
export function snapshotDeactivationTimeoutSql(defaultMinutes: number): { timeout: string; ownTimeoutOnly: boolean } {
  if (!Number.isSafeInteger(defaultMinutes) || defaultMinutes < 0) {
    // Interpolated into SQL: only a whole number may get there.
    throw new Error(`invalid default snapshot deactivation timeout: ${defaultMinutes}`)
  }
  if (defaultMinutes === 0) {
    return { timeout: 'org."snapshot_deactivation_timeout_minutes"', ownTimeoutOnly: true }
  }
  return {
    timeout: `COALESCE(org."snapshot_deactivation_timeout_minutes", ${defaultMinutes})`,
    ownTimeoutOnly: false,
  }
}
