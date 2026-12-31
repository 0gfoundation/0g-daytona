/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { SandboxService } from './sandbox.service'
import { Sandbox } from '../entities/sandbox.entity'
import { SandboxState } from '../enums/sandbox-state.enum'
import { SandboxDesiredState } from '../enums/sandbox-desired-state.enum'
import { BackupState } from '../enums/backup-state.enum'

// 0G: the runner found the container stopped, and nobody had asked for it. A machine restart does that to
// every sandbox that ran.
describe('SandboxService.updateState', () => {
  const OLD_BACKUP = 'registry:6000/daytona/backup-sandbox-1:2026-01-01T00-00-00-000Z'

  async function reported(newState: SandboxState, fields: Partial<Sandbox> = {}): Promise<Sandbox> {
    const stored: Sandbox = Object.assign(Object.create(Sandbox.prototype), {
      id: 'sandbox-1',
      organizationId: 'org-1',
      runnerId: 'runner-1',
      state: SandboxState.STARTED,
      desiredState: SandboxDesiredState.STARTED,
      pending: false,
      errorReason: null,
      recoverable: false,
      backupState: BackupState.COMPLETED,
      backupSnapshot: OLD_BACKUP,
      backupRegistryId: 'registry-1',
      existingBackupSnapshots: [{ snapshotName: OLD_BACKUP, createdAt: new Date('2026-01-01') }],
      ...fields,
    })
    const service = Object.create(SandboxService.prototype)
    service.logger = { debug: jest.fn(), warn: jest.fn(), error: jest.fn() }
    service.sandboxRepository = {
      findOne: async () => stored,
      updateWhere: async (_: string, { updateData }: { updateData: Partial<Sandbox> }) => {
        Object.assign(stored, updateData)
        stored.assertValid()
        stored.enforceInvariants()
        return stored
      },
    }
    await service.updateState('sandbox-1', newState)
    return stored
  }

  it.each([BackupState.COMPLETED, BackupState.IN_PROGRESS, BackupState.PENDING, BackupState.ERROR])(
    'has a sandbox that stopped by itself backed up anew (its backup was %s)',
    async (backupState) => {
      expect(await reported(SandboxState.STOPPED, { backupState })).toMatchObject({
        state: SandboxState.STOPPED,
        desiredState: SandboxDesiredState.STOPPED,
        backupState: BackupState.NONE,
        backupSnapshot: null,
        backupRegistryId: 'registry-1',
        existingBackupSnapshots: [{ snapshotName: OLD_BACKUP }],
      })
    },
  )

  it('keeps the backup of a sandbox whose container broke, for whoever repairs it', async () => {
    expect(await reported(SandboxState.ERROR)).toMatchObject({
      state: SandboxState.ERROR,
      backupState: BackupState.COMPLETED,
      backupSnapshot: OLD_BACKUP,
    })
  })
})
