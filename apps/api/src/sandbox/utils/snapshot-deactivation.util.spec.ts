/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { parseSnapshotDeactivationEnabled } from './snapshot-deactivation.util'

describe('parseSnapshotDeactivationEnabled', () => {
  it.each([[undefined], [''], ['   '], ['true'], [' TRUE ']])('keeps deactivation on for %p', (raw) => {
    expect(parseSnapshotDeactivationEnabled(raw)).toBe(true)
  })

  it.each([['false'], [' False ']])('switches it off for %p', (raw) => {
    expect(parseSnapshotDeactivationEnabled(raw)).toBe(false)
  })

  it.each([['0'], ['1'], ['no'], ['off'], ['flase']])('refuses %p', (raw) => {
    expect(() => parseSnapshotDeactivationEnabled(raw)).toThrow(/SNAPSHOT_DEACTIVATION_ENABLED/)
  })
})
