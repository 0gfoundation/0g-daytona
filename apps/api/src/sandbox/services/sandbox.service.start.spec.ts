/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { SandboxService } from './sandbox.service'
import { JobStateHandlerService } from './job-state-handler.service'
import { SandboxStartAction } from '../managers/sandbox-actions/sandbox-start.action'
import { SandboxEvents } from '../constants/sandbox-events.constants'
import { LockCode } from '../common/redis-lock.provider'
import { SandboxConflictError } from '../errors/sandbox-conflict.error'
import { Job } from '../entities/job.entity'
import { Sandbox } from '../entities/sandbox.entity'
import { SandboxState } from '../enums/sandbox-state.enum'
import { SandboxDesiredState } from '../enums/sandbox-desired-state.enum'
import { BackupState } from '../enums/backup-state.enum'
import { JobStatus } from '../enums/job-status.enum'
import { JobType } from '../enums/job-type.enum'
import { RunnerState } from '../enums/runner-state.enum'

const BACKUP = 'registry:6000/daytona/backup-sandbox-1:2026-01-01T00-00-00-000Z'
const LOCK = new LockCode('lock')

// One sandbox on a node with one runner. The service, the start action and the job handler are the real ones.
function node(fields: Partial<Sandbox>) {
  const stored: Sandbox = Object.assign(Object.create(Sandbox.prototype), {
    id: 'sandbox-1',
    organizationId: 'org-1',
    region: 'us',
    runnerId: 'runner-1',
    prevRunnerId: null,
    pending: false,
    errorReason: null,
    recoverable: false,
    cpu: 1,
    mem: 1,
    disk: 1,
    gpu: 0,
    backupState: BackupState.COMPLETED,
    backupSnapshot: BACKUP,
    backupRegistryId: 'registry-1',
    existingBackupSnapshots: [{ snapshotName: BACKUP, createdAt: new Date('2026-01-01') }],
    ...fields,
  })
  const world = {
    container: true,
    runner: RunnerState.READY,
    room: true,
    registry: undefined as string | undefined,
    suspended: false,
    lockIsHeld: false,
    locks: 0,
    children: [] as { child: Partial<Sandbox> }[],
    // the type of a job that has not ended
    unfinished: [] as JobType[],
    // what the runner did for the sandbox
    done: [] as string[],
    events: [] as string[],
    beforeWrite: () => undefined as void,
  }
  const logger = { debug: jest.fn(), log: jest.fn(), warn: jest.fn(), error: jest.fn() }
  const save = async (_: string, { updateData }: { updateData: Partial<Sandbox> }) => {
    Object.assign(stored, updateData)
    stored.assertValid()
    stored.enforceInvariants()
    return stored
  }
  const sandboxRepository = {
    findOneByOrFail: async () => stored,
    findOne: async () => stored,
    update: save,
    updateWhere: async (id: string, p: { updateData: Partial<Sandbox>; whereCondition: Partial<Sandbox> }) => {
      world.beforeWrite()
      for (const [field, value] of Object.entries(p.whereCondition)) {
        if ((stored as any)[field] !== value) {
          throw new SandboxConflictError()
        }
      }
      return save(id, p)
    },
  }
  const jobHandler = Object.assign(Object.create(JobStateHandlerService.prototype), { logger, sandboxRepository })
  const ended = (type: JobType, errorMessage: string | null = null) =>
    jobHandler.handleJobCompletion(
      Object.assign(Object.create(Job.prototype), {
        id: 'job-1',
        runnerId: 'runner-1',
        resourceId: 'sandbox-1',
        type,
        status: errorMessage ? JobStatus.FAILED : JobStatus.COMPLETED,
        errorMessage,
      }),
    )
  const runner = () => ({ id: 'runner-1', state: world.runner, unschedulable: false, availabilityScore: 100 })
  const shared = {
    logger,
    sandboxRepository,
    runnerService: {
      findOneOrFail: async () => runner(),
      findAvailableRunners: async () => (world.room ? [runner()] : []),
    },
    runnerAdapterFactory: {
      create: async () => ({
        startSandbox: async () => world.done.push('started the container'),
        createSandbox: async (_: Sandbox, from: string) => world.done.push(`restored ${from}`),
        inspectSnapshotInRegistry: async () => {
          if (world.registry) {
            throw new Error(world.registry)
          }
        },
      }),
    },
    dockerRegistryService: { findOne: async () => ({ id: 'registry-1', url: 'http://registry:6000' }) },
    organizationService: {
      findOne: async () => ({ id: 'org-1' }),
      assertOrganizationIsNotSuspended: () => {
        if (world.suspended) {
          throw new Error('suspended')
        }
      },
    },
    regionService: { findOne: async () => ({ id: 'us' }) },
    sandboxForkRepository: { find: async () => world.children },
    jobRepository: {
      count: async ({ where }: any) =>
        where.completedAt?.type === 'isNull' && where.resourceId === 'sandbox-1'
          ? world.unfinished.filter((type) => where.type.value.includes(type)).length
          : NaN,
    },
    configService: { get: () => undefined, getOrThrow: () => 10 },
    redis: { get: async () => null, setex: async () => undefined, del: async () => undefined },
    redisLockProvider: {
      getCode: async () => LOCK,
      waitForLock: async () => {
        if (world.lockIsHeld) {
          throw new Error('Timed out')
        }
        world.locks++
      },
      unlock: async () => world.locks--,
    },
  }
  const quotas = jest.fn(async () => ({}))
  const service: SandboxService = Object.assign(Object.create(SandboxService.prototype), shared, {
    findOneByIdOrName: async () => Object.assign(Object.create(Sandbox.prototype), stored),
    validateOrganizationQuotas: quotas,
    eventEmitter: { emit: (name: string) => world.events.push(name) },
  })
  const startAction: SandboxStartAction = Object.assign(Object.create(SandboxStartAction.prototype), shared)
  return {
    world,
    stored,
    quotas,
    ended,
    start: () => service.start('sandbox-1', { id: 'org-1' } as any),
    stop: () => service.stop('sandbox-1', 'org-1'),
    destroy: () => service.destroy('sandbox-1', 'org-1'),
    pass: () => startAction.run(stored, LOCK),
  }
}

describe('SandboxService.start of a sandbox in error', () => {
  const inError = { state: SandboxState.ERROR, desiredState: SandboxDesiredState.STARTED, errorReason: 'it broke' }

  it.each([SandboxDesiredState.STARTED, SandboxDesiredState.STOPPED, SandboxDesiredState.ARCHIVED])(
    'starts its container again, which has its files (it was to be %s)',
    async (desiredState) => {
      const n = node({ ...inError, desiredState, recoverable: true })
      await n.start()
      expect(n.stored).toMatchObject({
        state: SandboxState.STOPPED,
        desiredState: SandboxDesiredState.STARTED,
        pending: true,
        runnerId: 'runner-1',
        errorReason: null,
        recoverable: false,
      })
      expect(n.stored.authToken).toBeTruthy()
      expect(n.quotas).toHaveBeenCalledTimes(1)
      expect(n.world.events).toEqual([SandboxEvents.STARTED])

      await n.pass()
      expect(n.stored.state).toBe(SandboxState.STARTING)
      await n.ended(JobType.START_SANDBOX)
      expect(n.stored).toMatchObject({ state: SandboxState.STARTED, backupState: BackupState.NONE })
      expect(n.world.done).toEqual(['started the container'])
    },
  )

  it('restores it from its backup once the runner says that the container is gone', async () => {
    const n = node(inError)
    await n.start()
    await n.pass()
    await n.ended(JobType.START_SANDBOX, 'Error response from daemon: No such container: sandbox-1')
    await n.pass()
    await n.ended(JobType.CREATE_SANDBOX)
    expect(n.stored.state).toBe(SandboxState.STARTED)
    expect(n.world.done).toEqual(['started the container', `restored ${BACKUP}`])
  })

  it('restores it from its backup when no runner has it', async () => {
    const n = node({ ...inError, runnerId: null })
    await n.start()
    expect(n.stored).toMatchObject({
      state: SandboxState.ARCHIVED,
      desiredState: SandboxDesiredState.STARTED,
      pending: true,
    })
    await n.pass()
    expect(n.world.done).toEqual([`restored ${BACKUP}`])
  })

  it.each([
    ['is nowhere', { ...inError, runnerId: null as string | null, backupState: BackupState.ERROR }],
    ['is being deleted', { ...inError, desiredState: SandboxDesiredState.DESTROYED }],
    ['was never built', { ...inError, state: SandboxState.BUILD_FAILED }],
  ])('refuses it when it %s', async (_, fields) => {
    const n = node(fields)
    await expect(n.start()).rejects.toThrow('Sandbox is in an errored state')
    expect(n.stored).toMatchObject(fields)
    expect(n.world.events).toEqual([])
  })

  it('refuses it to a suspended organization', async () => {
    const n = node(inError)
    n.world.suspended = true
    await expect(n.start()).rejects.toThrow('suspended')
    expect(n.stored).toMatchObject(inError)
  })
})

describe('a start that waits', () => {
  const waiting = { desiredState: SandboxDesiredState.STARTED, pending: true }
  const stopped = { ...waiting, state: SandboxState.STOPPED }
  const archived = { ...waiting, state: SandboxState.ARCHIVED, runnerId: null as string | null }
  const archiving = { ...waiting, state: SandboxState.ARCHIVING }
  type Broken = (n: ReturnType<typeof node>) => void

  const cases: [string, Partial<Sandbox>, Broken, SandboxDesiredState][] = [
    ['for the runner', stopped, (n) => (n.world.runner = RunnerState.UNRESPONSIVE), SandboxDesiredState.STOPPED],
    ['for room on the runner', archived, (n) => (n.world.room = false), SandboxDesiredState.ARCHIVED],
    [
      'for the registry',
      archived,
      (n) => (n.world.registry = 'received unexpected HTTP status: 500 Internal Server Error'),
      SandboxDesiredState.ARCHIVED,
    ],
    [
      'for the runner, which was archiving it',
      archiving,
      (n) => (n.world.runner = RunnerState.UNRESPONSIVE),
      SandboxDesiredState.ARCHIVED,
    ],
  ]

  it.each(cases)('%s can be stopped, and the sandbox is what it was', async (_, fields, breaks, desiredState) => {
    const n = node(fields)
    breaks(n)
    await n.pass()
    await expect(n.stop()).resolves.toMatchObject({ state: fields.state, desiredState, pending: false })
    expect(n.stored).toMatchObject({ state: fields.state, desiredState, pending: false, backupSnapshot: BACKUP })
    expect(n.world).toMatchObject({ done: [], locks: 0 })
  })

  it.each(cases)('%s does not keep the sandbox from being deleted', async (_, fields, breaks) => {
    const n = node(fields)
    breaks(n)
    await n.pass()
    await n.destroy()
    expect(n.stored).toMatchObject({ desiredState: SandboxDesiredState.DESTROYED, pending: true })
    expect(n.world).toMatchObject({ done: [], events: [SandboxEvents.DESTROYED], locks: 0 })
  })

  it.each([JobType.START_SANDBOX, JobType.CREATE_SANDBOX, JobType.RECOVER_SANDBOX])(
    'is under way once the runner has a job for it (%s)',
    async (type) => {
      const n = node(stopped)
      n.world.unfinished = [type]
      await expect(n.stop()).rejects.toThrow('Sandbox state change in progress')
      await expect(n.destroy()).rejects.toThrow('Sandbox state change in progress')
      expect(n.stored).toMatchObject(stopped)
      expect(n.world.locks).toBe(0)
    },
  )

  it('can be stopped while the runner backs the sandbox up or takes the container away', async () => {
    const n = node(archiving)
    n.world.unfinished = [JobType.CREATE_BACKUP, JobType.DESTROY_SANDBOX]
    await n.stop()
    expect(n.stored).toMatchObject({ state: SandboxState.ARCHIVING, desiredState: SandboxDesiredState.ARCHIVED })
  })

  it('is left alone while somebody else works on the sandbox', async () => {
    const n = node(stopped)
    n.world.lockIsHeld = true
    await expect(n.stop()).rejects.toThrow('Sandbox state change in progress')
    expect(n.stored).toMatchObject(stopped)
    expect(n.world.locks).toBe(0)
  })

  it.each([stopped, archived])('is not taken back when it has just begun (%j)', async (fields) => {
    const n = node(fields)
    n.world.beforeWrite = () => void (n.stored.state = SandboxState.RESTORING)
    await expect(n.stop()).rejects.toThrow('Sandbox was modified by another operation')
    expect(n.stored).toMatchObject({ state: SandboxState.RESTORING, desiredState: SandboxDesiredState.STARTED })
    expect(n.world.locks).toBe(0)
  })

  it.each([SandboxState.STARTING, SandboxState.RESTORING, SandboxState.CREATING])(
    'has begun when the sandbox is %s',
    async (state) => {
      const n = node({ ...waiting, state })
      await expect(n.stop()).rejects.toThrow('Sandbox state change in progress')
      await expect(n.destroy()).rejects.toThrow('Sandbox state change in progress')
      expect(n.stored).toMatchObject({ ...waiting, state })
    },
  )

  it('goes on when the sandbox may not be deleted because of its forks', async () => {
    const n = node(stopped)
    n.world.children = [{ child: { desiredState: SandboxDesiredState.STARTED } }]
    await expect(n.destroy()).rejects.toThrow('active fork children')
    expect(n.stored).toMatchObject(stopped)
  })
})
