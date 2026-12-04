/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { ForbiddenException } from '@nestjs/common'
import { SnapshotService } from './snapshot.service'
import { SnapshotState } from '../enums/snapshot-state.enum'

// 0G: a system admin may delete a general snapshot.
describe('SnapshotService.removeSnapshot', () => {
  function service(general: boolean): { svc: SnapshotService; update: jest.Mock } {
    const update = jest.fn(async () => undefined)
    const svc = Object.create(SnapshotService.prototype)
    svc.snapshotRepository = { findOne: async () => ({ id: 'snap-1', general }), update }
    return { svc, update }
  }

  it('refuses a general snapshot by default', async () => {
    const { svc, update } = service(true)
    await expect(svc.removeSnapshot('snap-1')).rejects.toThrow(ForbiddenException)
    expect(update).not.toHaveBeenCalled()
  })

  it('removes a general snapshot for a system admin', async () => {
    const { svc, update } = service(true)
    await svc.removeSnapshot('snap-1', true)
    expect(update).toHaveBeenCalledWith(
      'snap-1',
      expect.objectContaining({ updateData: { state: SnapshotState.REMOVING } }),
    )
  })

  it('removes an organization’s snapshot either way', async () => {
    const { svc, update } = service(false)
    await svc.removeSnapshot('snap-1')
    expect(update).toHaveBeenCalledTimes(1)
  })
})
