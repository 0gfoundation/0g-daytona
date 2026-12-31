/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { JobStateHandlerService } from './job-state-handler.service'
import { Sandbox } from '../entities/sandbox.entity'
import { Job } from '../entities/job.entity'
import { SandboxState } from '../enums/sandbox-state.enum'
import { SandboxDesiredState } from '../enums/sandbox-desired-state.enum'
import { BackupState } from '../enums/backup-state.enum'
import { JobStatus } from '../enums/job-status.enum'
import { JobType } from '../enums/job-type.enum'

// 0G: a sandbox whose container is gone comes back from its backup when it is asked to start.
describe('JobStateHandlerService', () => {
  const RUNNER = 'runner-1'
  const GONE = 'Error response from daemon: No such container: sandbox-1'

  function sandbox(fields: Partial<Sandbox>): Sandbox {
    return Object.assign(Object.create(Sandbox.prototype), {
      id: 'sandbox-1',
      organizationId: 'org-1',
      runnerId: RUNNER,
      prevRunnerId: null,
      pending: true,
      errorReason: null,
      recoverable: false,
      backupState: BackupState.COMPLETED,
      backupSnapshot: 'registry:6000/daytona/backup-sandbox-1:20260101',
      backupRegistryId: 'registry-1',
      existingBackupSnapshots: [],
      ...fields,
    })
  }

  // The outcome of a job, stored as SandboxRepository.update stores it.
  async function after(before: Sandbox, job: Partial<Job>): Promise<{ stored: Sandbox; updates: number }> {
    let updates = 0
    const repository = {
      findOne: async () => before,
      update: async (_: string, { updateData, entity }: { updateData: Partial<Sandbox>; entity: Sandbox }) => {
        updates++
        Object.assign(entity, updateData)
        entity.assertValid()
        entity.enforceInvariants()
        return entity
      },
    }
    const handler = Object.create(JobStateHandlerService.prototype)
    handler.sandboxRepository = repository
    handler.logger = { debug: jest.fn(), warn: jest.fn(), error: jest.fn() }
    await handler.handleJobCompletion(
      Object.assign(Object.create(Job.prototype), {
        id: 'job-1',
        runnerId: RUNNER,
        resourceId: before.id,
        errorMessage: null,
        ...job,
      }),
    )
    return { stored: before, updates }
  }

  const toBeRestored = {
    state: SandboxState.ARCHIVED,
    desiredState: SandboxDesiredState.STARTED,
    pending: true,
    runnerId: null,
    prevRunnerId: null,
    errorReason: null,
    backupState: BackupState.COMPLETED,
    backupSnapshot: 'registry:6000/daytona/backup-sandbox-1:20260101',
  }

  describe('when the container was removed for the archive', () => {
    const removed = { type: JobType.DESTROY_SANDBOX, status: JobStatus.COMPLETED }

    it.each([SandboxState.ARCHIVING, SandboxState.STOPPED])(
      'restores a sandbox that was asked to start meanwhile (%s)',
      async (state) => {
        const { stored } = await after(sandbox({ state, desiredState: SandboxDesiredState.STARTED }), removed)
        expect(stored).toMatchObject(toBeRestored)
      },
    )

    it('restores it as well when the runner never reported the removal', async () => {
      const { stored } = await after(
        sandbox({ state: SandboxState.ARCHIVING, desiredState: SandboxDesiredState.STARTED }),
        { ...removed, status: JobStatus.FAILED, errorMessage: 'Job timed out' },
      )
      expect(stored).toMatchObject(toBeRestored)
    })

    it('archives a sandbox that nobody asked to start', async () => {
      const { stored } = await after(
        sandbox({ state: SandboxState.ARCHIVING, desiredState: SandboxDesiredState.ARCHIVED, pending: false }),
        removed,
      )
      expect(stored).toMatchObject({
        ...toBeRestored,
        desiredState: SandboxDesiredState.ARCHIVED,
        pending: false,
      })
    })

    it('leaves a sandbox alone whose backup is not complete', async () => {
      const { stored, updates } = await after(
        sandbox({
          state: SandboxState.ARCHIVING,
          desiredState: SandboxDesiredState.STARTED,
          backupState: BackupState.IN_PROGRESS,
        }),
        removed,
      )
      expect(updates).toBe(0)
      expect(stored).toMatchObject({ state: SandboxState.ARCHIVING, runnerId: RUNNER })
    })

    it.each([SandboxState.STARTED, SandboxState.STARTING, SandboxState.STOPPED])(
      'leaves a sandbox alone that lives on another runner by now (%s)',
      async (state) => {
        const { stored, updates } = await after(
          sandbox({ state, desiredState: SandboxDesiredState.STARTED, runnerId: 'runner-2' }),
          removed,
        )
        expect(updates).toBe(0)
        expect(stored).toMatchObject({ state, runnerId: 'runner-2' })
      },
    )

    it('leaves a sandbox alone that runs', async () => {
      const { updates } = await after(
        sandbox({ state: SandboxState.STARTED, desiredState: SandboxDesiredState.STARTED, pending: false }),
        removed,
      )
      expect(updates).toBe(0)
    })
  })

  describe('when a start fails', () => {
    const starting = { state: SandboxState.STARTING, desiredState: SandboxDesiredState.STARTED }
    const failed = { type: JobType.START_SANDBOX, status: JobStatus.FAILED }

    it.each([GONE, JSON.stringify({ errorReason: GONE, recoverable: true })])(
      'restores the sandbox when its container is gone (%s)',
      async (errorMessage) => {
        const { stored } = await after(sandbox(starting), { ...failed, errorMessage })
        expect(stored).toMatchObject(toBeRestored)
      },
    )

    it.each([
      ['its backup is not complete', { backupState: BackupState.IN_PROGRESS }],
      ['there is no backup', { backupState: BackupState.NONE, backupSnapshot: null }],
      ['nobody knows where its backup is', { backupRegistryId: null }],
    ])('reports the error when %s', async (_, fields) => {
      const { stored } = await after(sandbox({ ...starting, ...fields }), { ...failed, errorMessage: GONE })
      expect(stored).toMatchObject({ state: SandboxState.ERROR, errorReason: GONE, runnerId: RUNNER })
    })

    it('never restores a sandbox that runs', async () => {
      const { stored } = await after(
        sandbox({ state: SandboxState.STARTED, desiredState: SandboxDesiredState.STARTED, pending: false }),
        { ...failed, errorMessage: GONE },
      )
      expect(stored).toMatchObject({ state: SandboxState.ERROR, runnerId: RUNNER })
    })

    it.each(['port is already allocated', 'Error response from daemon: No such container: sandbox-2'])(
      'reports every other error (%s)',
      async (errorMessage) => {
        const { stored } = await after(sandbox(starting), { ...failed, errorMessage })
        expect(stored).toMatchObject({ state: SandboxState.ERROR, errorReason: errorMessage, runnerId: RUNNER })
      },
    )
  })

  describe('when a backup ends', () => {
    const SNAPSHOT = 'registry:6000/daytona/backup-sandbox-1:20260101'
    const stopped = { state: SandboxState.STOPPED, desiredState: SandboxDesiredState.STOPPED, pending: false }

    function backup(status: JobStatus, errorMessage: string | null = null): Partial<Job> {
      return { type: JobType.CREATE_BACKUP, status, errorMessage, payload: JSON.stringify({ snapshot: SNAPSHOT }) }
    }

    it.each([backup(JobStatus.COMPLETED), backup(JobStatus.FAILED, 'context canceled')])(
      'does not count one that began before the sandbox stopped ($status)',
      async (job) => {
        const { stored, updates } = await after(
          sandbox({ ...stopped, backupState: BackupState.NONE, backupSnapshot: null }),
          job,
        )
        expect(updates).toBe(0)
        expect(stored).toMatchObject({ backupState: BackupState.NONE, backupSnapshot: null })
      },
    )

    it('counts the one that was made of the stopped container', async () => {
      const { stored } = await after(
        sandbox({ ...stopped, backupState: BackupState.IN_PROGRESS, backupSnapshot: SNAPSHOT }),
        backup(JobStatus.COMPLETED),
      )
      expect(stored).toMatchObject({
        backupState: BackupState.COMPLETED,
        backupSnapshot: SNAPSHOT,
        existingBackupSnapshots: [{ snapshotName: SNAPSHOT }],
      })
    })

    it('counts one whose name was lost', async () => {
      const { stored } = await after(
        sandbox({ ...stopped, backupState: BackupState.IN_PROGRESS, backupSnapshot: null }),
        backup(JobStatus.COMPLETED),
      )
      expect(stored).toMatchObject({ backupState: BackupState.COMPLETED, backupSnapshot: SNAPSHOT })
    })
  })
})
