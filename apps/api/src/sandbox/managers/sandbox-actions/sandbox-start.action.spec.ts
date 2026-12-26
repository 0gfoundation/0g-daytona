/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { SandboxStartAction } from './sandbox-start.action'
import { DONT_SYNC_AGAIN } from './sandbox.action'
import { LockCode } from '../../common/redis-lock.provider'
import { Sandbox } from '../../entities/sandbox.entity'
import { JobConflictError } from '../../errors/job-conflict.error'
import { SandboxState } from '../../enums/sandbox-state.enum'
import { SandboxDesiredState } from '../../enums/sandbox-desired-state.enum'
import { BackupState } from '../../enums/backup-state.enum'
import { RunnerState } from '../../enums/runner-state.enum'

// 0G: which backup an archived sandbox comes back from. An older one lacks what was written since.
describe('SandboxStartAction, the restore of an archived sandbox', () => {
  const NEWEST = 'registry:6000/daytona/backup-sandbox-1:2026-01-02T00-00-00-000Z'
  const OLDER = 'registry:6000/daytona/backup-sandbox-1:2026-01-01T00-00-00-000Z'
  const LOCK = new LockCode('lock')

  // What the adapter throws for an inspection that the runner reported as failed.
  const daemonSays = (words: string) =>
    new Error(
      `Snapshot X failed to inspect in registry on runner runner-1. Error: Error response from daemon: ${words}`,
    )
  const MISSING = daemonSays('manifest unknown: manifest unknown')

  function archivedSandbox(): Sandbox {
    return Object.assign(Object.create(Sandbox.prototype), {
      id: 'sandbox-1',
      organizationId: 'org-1',
      state: SandboxState.ARCHIVED,
      desiredState: SandboxDesiredState.STARTED,
      pending: true,
      runnerId: null,
      prevRunnerId: null,
      errorReason: null,
      recoverable: false,
      backupState: BackupState.COMPLETED,
      backupSnapshot: NEWEST,
      backupRegistryId: 'registry-1',
      existingBackupSnapshots: [
        { snapshotName: OLDER, createdAt: new Date('2026-01-01') },
        { snapshotName: NEWEST, createdAt: new Date('2026-01-02') },
      ],
    })
  }

  // One runner. `answer` is what comes back when it is asked for a backup: an error, or nothing when it is there.
  function startAction(answer: (snapshot: string) => Error | undefined) {
    const restoredFrom: string[] = []
    const redis = new Map<string, string>()
    const runner = { id: 'runner-1', state: RunnerState.READY, unschedulable: false }
    const action: SandboxStartAction = Object.assign(Object.create(SandboxStartAction.prototype), {
      logger: { debug: jest.fn(), warn: jest.fn(), error: jest.fn() },
      organizationService: { findOne: async () => ({ id: 'org-1' }) },
      dockerRegistryService: { findOne: async () => ({ id: 'registry-1', url: 'http://registry:6000' }) },
      runnerService: { findAvailableRunners: async () => [runner] },
      runnerAdapterFactory: {
        create: async () => ({
          inspectSnapshotInRegistry: async (snapshot: string) => {
            const error = answer(snapshot)
            if (error) {
              throw error
            }
          },
          createSandbox: async (_: Sandbox, snapshot: string) => {
            restoredFrom.push(snapshot)
          },
        }),
      },
      redis: {
        get: async (key: string) => redis.get(key) ?? null,
        setex: async (key: string, _: number, value: string) => redis.set(key, value),
        del: async (key: string) => redis.delete(key),
      },
      redisLockProvider: { getCode: async () => LOCK },
      configService: { get: () => undefined },
      sandboxRepository: {
        update: async (_: string, { updateData, entity }: { updateData: Partial<Sandbox>; entity: Sandbox }) => {
          Object.assign(entity, updateData)
          entity.enforceInvariants()
          return entity
        },
      },
    })
    return { action, restoredFrom }
  }

  it('takes the newest backup', async () => {
    const { action, restoredFrom } = startAction(() => undefined)
    const sandbox = archivedSandbox()
    await action.run(sandbox, LOCK)
    expect(restoredFrom).toEqual([NEWEST])
    expect(sandbox).toMatchObject({ state: SandboxState.RESTORING, runnerId: 'runner-1' })
  })

  it.each([
    ['the registry is away', daemonSays('Get "http://registry:6000/v2/": dial tcp: connect: connection refused')],
    ['its name is unknown', daemonSays('Get "http://registry:6000/v2/": dial tcp: lookup registry: no such host')],
    ['the runner does not answer', new Error('Snapshot X not found in registry on runner runner-1')],
    ['the last question is still open', new JobConflictError()],
  ])('waits for the newest backup while nobody can say whether it is there (%s)', async (_, error) => {
    let away = true
    const { action, restoredFrom } = startAction((snapshot) => (away && snapshot === NEWEST ? error : undefined))
    const sandbox = archivedSandbox()

    for (let pass = 0; pass < 20; pass++) {
      expect(await action.run(sandbox, LOCK)).toBe(DONT_SYNC_AGAIN)
    }
    expect(restoredFrom).toEqual([])
    expect(sandbox).toMatchObject({
      state: SandboxState.ARCHIVED,
      desiredState: SandboxDesiredState.STARTED,
      pending: true,
      errorReason: null,
    })

    away = false
    await action.run(sandbox, LOCK)
    expect(restoredFrom).toEqual([NEWEST])
  })

  it('takes the backup before when the registry does not hold the newest', async () => {
    const { action, restoredFrom } = startAction((snapshot) => (snapshot === NEWEST ? MISSING : undefined))
    await action.run(archivedSandbox(), LOCK)
    expect(restoredFrom).toEqual([OLDER])
  })

  it('reports an error when the registry holds no backup', async () => {
    const { action, restoredFrom } = startAction(() => MISSING)
    const sandbox = archivedSandbox()
    for (let pass = 0; pass < 3; pass++) {
      expect(await action.run(sandbox, LOCK)).toBe(DONT_SYNC_AGAIN)
      expect(sandbox.state).toBe(SandboxState.ARCHIVED)
    }
    await action.run(sandbox, LOCK)
    expect(sandbox).toMatchObject({ state: SandboxState.ERROR, errorReason: 'No valid backup snapshot found' })
    expect(restoredFrom).toEqual([])
  })
})
