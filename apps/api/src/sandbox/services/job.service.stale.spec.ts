/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { FindOperator } from 'typeorm'
import { JobService } from './job.service'
import { Job } from '../entities/job.entity'
import { JobStatus } from '../enums/job-status.enum'
import { JobType } from '../enums/job-type.enum'

// 0G: a machine was off for an hour while its runner worked on a job.
describe('JobService.handleStaleJobs', () => {
  const MINUTE = 60 * 1000
  const START = new Date('2026-01-01T12:00:00Z').getTime()

  afterEach(() => jest.useRealTimers())

  // An API that starts now, with one job that was last heard of an hour ago.
  function startedApi(type: JobType) {
    jest.useFakeTimers({ now: START })
    const job: Job = Object.assign(Object.create(Job.prototype), {
      id: 'job-1',
      type,
      status: JobStatus.IN_PROGRESS,
      resourceId: 'sandbox-1',
      updatedAt: new Date(START - 60 * MINUTE),
    })
    const jobs = {
      find: async ({ where }: { where: Record<string, FindOperator<unknown>> }) =>
        job.status === JobStatus.IN_PROGRESS &&
        (where.type.value as JobType[]).includes(job.type) &&
        job.updatedAt < (where.updatedAt.value as Date)
          ? [job]
          : [],
      findOneBy: async () => job,
      findOne: async () => job,
      save: async (changed: Job) => Object.assign(job, changed, { updatedAt: new Date() }),
    }
    const handled: JobStatus[] = []
    const handleJobCompletion = async (ended: Job) => void handled.push(ended.status)
    const service = new JobService(jobs as never, {} as never, { handleJobCompletion } as never)
    Object.assign(service, { logger: { debug: jest.fn(), warn: jest.fn(), error: jest.fn() } })
    return { service, job, handled }
  }

  it.each([
    [JobType.START_SANDBOX, 10],
    [JobType.CREATE_SANDBOX, 30],
  ])('lets a runner take up its %s job for %i minutes after a start', async (type, minutes) => {
    const { service, job } = startedApi(type)
    await service.handleStaleJobs()
    expect(job.status).toBe(JobStatus.IN_PROGRESS)

    jest.setSystemTime(START + minutes * MINUTE - 1)
    await service.handleStaleJobs()
    expect(job.status).toBe(JobStatus.IN_PROGRESS)

    jest.setSystemTime(START + minutes * MINUTE)
    await service.handleStaleJobs()
    expect(job).toMatchObject({
      status: JobStatus.FAILED,
      errorMessage: `Job timed out - no update received for ${minutes} minutes`,
    })
  })

  it.each([JobType.CREATE_SANDBOX, JobType.START_SANDBOX, JobType.STOP_SANDBOX, JobType.DESTROY_SANDBOX])(
    'takes the result of a %s job that a runner ended after it was given up',
    async (type) => {
      const { service, job, handled } = startedApi(type)
      jest.setSystemTime(START + 60 * MINUTE)
      await service.handleStaleJobs()
      await service.updateJobStatus('job-1', JobStatus.COMPLETED)
      expect(job).toMatchObject({ status: JobStatus.COMPLETED, errorMessage: null })
      expect(handled).toEqual([JobStatus.FAILED, JobStatus.COMPLETED])
    },
  )

  it('does not take back a failure that the runner had reported', async () => {
    const { service, job, handled } = startedApi(JobType.START_SANDBOX)
    await service.updateJobStatus('job-1', JobStatus.FAILED, 'no space left on device')
    await expect(service.updateJobStatus('job-1', JobStatus.COMPLETED)).rejects.toThrow('Invalid job status transition')
    expect(job).toMatchObject({ status: JobStatus.FAILED, errorMessage: 'no space left on device' })
    expect(handled).toEqual([JobStatus.FAILED])
  })

  it.each([JobType.CREATE_BACKUP, JobType.RESIZE_SANDBOX, JobType.SNAPSHOT_SANDBOX, JobType.FORK_SANDBOX])(
    'does not take a late result of a %s job, whose sandbox has gone on without it',
    async (type) => {
      const { service, job } = startedApi(type)
      jest.setSystemTime(START + 180 * MINUTE)
      await service.handleStaleJobs()
      await expect(service.updateJobStatus('job-1', JobStatus.COMPLETED)).rejects.toThrow(
        'Invalid job status transition',
      )
      expect(job.status).toBe(JobStatus.FAILED)
    },
  )
})
