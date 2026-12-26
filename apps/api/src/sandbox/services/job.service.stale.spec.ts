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
    const service = new JobService(jobs as never, {} as never, { handleJobCompletion: async () => undefined } as never)
    Object.assign(service, { logger: { debug: jest.fn(), warn: jest.fn(), error: jest.fn() } })
    return { service, job }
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
})
