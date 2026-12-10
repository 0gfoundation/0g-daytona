/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { SnapshotController } from './snapshot.controller'
import { SystemRole } from '../../user/enums/system-role.enum'

// 0G: only a system admin's delete may remove a general snapshot.
describe('SnapshotController.removeSnapshot', () => {
  it.each([
    [SystemRole.ADMIN, true],
    [SystemRole.USER, false],
    ['owner', false],
    [undefined, false],
  ])('for role %p, allows a general snapshot: %p', async (role, allowGeneral) => {
    const controller = Object.create(SnapshotController.prototype)
    controller.snapshotService = { removeSnapshot: jest.fn(async () => undefined) }

    await controller.removeSnapshot({ role, organizationId: 'org-1' }, 'snap-1')

    expect(controller.snapshotService.removeSnapshot).toHaveBeenCalledWith('snap-1', allowGeneral)
  })
})
