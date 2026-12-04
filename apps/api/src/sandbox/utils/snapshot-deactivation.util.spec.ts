/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import {
  DEFAULT_SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES,
  parseSnapshotDeactivationTimeout,
  snapshotDeactivationTimeoutSql,
} from './snapshot-deactivation.util'

describe('parseSnapshotDeactivationTimeout', () => {
  it.each([[undefined], [''], ['   ']])('keeps Daytona’s 14 days for %p', (raw) => {
    expect(parseSnapshotDeactivationTimeout(raw)).toBe(DEFAULT_SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES)
    expect(DEFAULT_SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES).toBe(20160)
  })

  it.each([
    ['0', 0],
    ['60', 60],
    [' 1440 ', 1440],
  ])('reads %p as %p minutes', (raw, minutes) => {
    expect(parseSnapshotDeactivationTimeout(raw)).toBe(minutes)
  })

  it.each([['-1'], ['1.5'], ['14d'], ['abc'], ['1e3'], ['99999999999999999999']])('refuses %p', (raw) => {
    expect(() => parseSnapshotDeactivationTimeout(raw)).toThrow(/SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES/)
  })
})

describe('snapshotDeactivationTimeoutSql', () => {
  it('falls back to the default for organizations without their own', () => {
    expect(snapshotDeactivationTimeoutSql(20160)).toEqual({
      timeout: 'COALESCE(org."snapshot_deactivation_timeout_minutes", 20160)',
      ownTimeoutOnly: false,
    })
  })

  it('with 0, uses only organizations’ own timeouts', () => {
    expect(snapshotDeactivationTimeoutSql(0)).toEqual({
      timeout: 'org."snapshot_deactivation_timeout_minutes"',
      ownTimeoutOnly: true,
    })
  })

  it.each([[-1], [1.5], [NaN], [Infinity]])('refuses %p, which would reach SQL', (minutes) => {
    expect(() => snapshotDeactivationTimeoutSql(minutes)).toThrow()
  })
})
