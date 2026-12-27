/*
 * Copyright 2026 0G Labs
 * SPDX-License-Identifier: AGPL-3.0
 */

import { INestApplication } from '@nestjs/common'
import { Test } from '@nestjs/testing'
import { ClientRequest, get } from 'http'
import { AddressInfo } from 'net'
import { JobController } from './job.controller'
import { JobService } from '../services/job.service'
import { JobStatus } from '../dto/job.dto'
import { ContentTypeInterceptor } from '../../common/interceptors/content-type.interceptors'
import { AuthenticatedRateLimitGuard } from '../../common/guards/authenticated-rate-limit.guard'
import { RunnerAuthContextGuard } from '../guards/runner-auth-context.guard'
import { JobAccessGuard } from '../guards/job-access.guard'

type Row = { id: string; runnerId: string; status: JobStatus; startedAt: Date | null; createdAt: Date; updatedAt: Date }
type Answer = { status: number; body: string }

// The table of jobs and the queue of hints, as far as a poll uses them.
class Store {
  rows: Row[] = []
  slow: Promise<void> | undefined
  private hints: string[] = []
  private readonly waiting = new Set<(hint: [string, string]) => void>()

  readonly jobs = {
    find: async ({ where }: { where: Partial<Row> }) => this.matching(where).map((row) => ({ ...row })),
    save: async (job: Row) => {
      Object.assign(this.row(job.id), job)
      await this.slow
      return { ...job }
    },
    update: async (where: Partial<Row>, change: Partial<Row>) => {
      this.matching(where).forEach((row) => Object.assign(row, change))
    },
  }

  readonly redis = {
    del: async () => (this.hints = []),
    lpush: async (key: string, id: string) => {
      const [first] = this.waiting
      if (first) {
        this.waiting.delete(first)
        first([key, id])
      } else {
        this.hints.push(id)
      }
    },
    duplicate: () => {
      let mine: (hint: [string, string]) => void
      return {
        brpop: (key: string) =>
          new Promise((resolve) => {
            if (this.hints.length > 0) return resolve([key, this.hints.pop()])
            mine = resolve
            this.waiting.add(mine)
          }),
        disconnect: () => this.waiting.delete(mine),
      }
    },
  }

  get polls(): number {
    return this.waiting.size
  }

  add(id: string): Promise<void> {
    const now = new Date()
    this.rows.push({
      id,
      runnerId: 'runner-1',
      status: JobStatus.PENDING,
      startedAt: null,
      createdAt: now,
      updatedAt: now,
    })
    return this.redis.lpush('runner:jobs:runner-1', id)
  }

  row(id: string): Row {
    return this.rows.find((row) => row.id === id)
  }

  private matching(where: Partial<Row>): Row[] {
    return this.rows.filter((row) => Object.entries(where).every(([name, value]) => row[name] === value))
  }
}

// 0G: a job is handed out once. A poll with nobody behind it any more must not keep one, or nobody works on the job
// until the API gives it up.
describe('JobController pollJobs', () => {
  let app: INestApplication
  let store: Store
  let known: Promise<void> | undefined
  let asked: number

  beforeEach(async () => {
    store = new Store()
    known = undefined
    asked = 0
    const pass = { canActivate: () => true }
    const module = await Test.createTestingModule({
      controllers: [JobController],
      providers: [{ provide: JobService, useValue: new JobService(store.jobs as any, store.redis as any, {} as any) }],
    })
      .overrideGuard(AuthenticatedRateLimitGuard)
      .useValue(pass)
      .overrideGuard(RunnerAuthContextGuard)
      .useValue({ canActivate: () => (asked++, known ? known.then(() => true) : true) })
      .overrideGuard(JobAccessGuard)
      .useValue(pass)
      .compile()
    app = module.createNestApplication({ logger: false })
    app.use((req: { user: unknown }, _res: unknown, next: () => void) => {
      req.user = { role: 'runner', runnerId: 'runner-1' }
      next()
    })
    // As in main.ts. It reads the request to its end before the controller is called.
    app.useGlobalInterceptors(new ContentTypeInterceptor())
    await app.listen(0, '127.0.0.1')
  })

  afterEach(async () => {
    app.getHttpServer().closeAllConnections()
    await app.close()
  })

  function poll(): { request: ClientRequest; answer: Promise<Answer> } {
    const { port } = app.getHttpServer().address() as AddressInfo
    let request: ClientRequest
    const answer = new Promise<Answer>((resolve) => {
      request = get({ host: '127.0.0.1', port, path: '/jobs/poll?timeout=30&limit=1' }, (res) => {
        let body = ''
        res.on('data', (chunk) => (body += chunk))
        res.on('end', () => resolve({ status: res.statusCode, body }))
      }).on('error', () => undefined)
    })
    return { request, answer }
  }

  async function until(what: () => boolean): Promise<void> {
    for (const begun = Date.now(); !what(); await new Promise((resolve) => setTimeout(resolve, 5))) {
      if (Date.now() - begun > 3000) throw new Error(`still not: ${what}`)
    }
  }

  function open(): { gate: Promise<void>; pass: () => void } {
    let pass: () => void
    const gate = new Promise<void>((resolve) => (pass = resolve))
    return { gate, pass }
  }

  async function goes(request: ClientRequest): Promise<void> {
    const connections = () =>
      new Promise<number>((resolve) => app.getHttpServer().getConnections((_: unknown, n: number) => resolve(n)))
    request.destroy()
    let left = await connections()
    await until(() => (connections().then((n) => (left = n)), left === 0))
  }

  async function expectTheNextPollToGet(id: string): Promise<void> {
    const { status, body } = await poll().answer
    expect(status).toBe(200)
    expect(JSON.parse(body).jobs.map((job: Row) => job.id)).toEqual([id])
    expect(store.row(id).status).toBe(JobStatus.IN_PROGRESS)
  }

  it('hands a job to the runner that waits', async () => {
    const waiting = poll()
    await until(() => store.polls === 1)

    await store.add('job-1')

    const { status, body } = await waiting.answer
    expect(status).toBe(200)
    expect(JSON.parse(body).jobs).toMatchObject([{ id: 'job-1', status: JobStatus.IN_PROGRESS }])
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(store.row('job-1').status).toBe(JobStatus.IN_PROGRESS)
  })

  it('takes none for a runner that went while it waited', async () => {
    const { request } = poll()
    await until(() => store.polls === 1)

    await goes(request)
    await until(() => store.polls === 0)
    await store.add('job-1')

    expect(store.row('job-1').status).toBe(JobStatus.PENDING)
    await expectTheNextPollToGet('job-1')
  })

  it('takes none for a runner that went before the wait began', async () => {
    const { gate, pass } = open()
    known = gate
    const { request } = poll()
    await until(() => asked === 1)

    await goes(request)
    pass()
    await new Promise((resolve) => setTimeout(resolve, 50))
    await store.add('job-1')

    expect(store.row('job-1').status).toBe(JobStatus.PENDING)
    await expectTheNextPollToGet('job-1')
  })

  // A runner goes while a job is claimed for it; released() lets the claim end.
  async function goneWhileClaiming(): Promise<{ released: () => void }> {
    const { gate, pass } = open()
    store.slow = gate
    const { request } = poll()
    await until(() => store.polls === 1)
    await store.add('job-1')
    await until(() => store.row('job-1').status === JobStatus.IN_PROGRESS)
    await goes(request)
    return { released: pass }
  }

  it('gives a job back when the runner went while it was claimed', async () => {
    const { released } = await goneWhileClaiming()

    released()
    await until(() => store.row('job-1').status === JobStatus.PENDING)

    expect(store.row('job-1').startedAt).toBeNull()
    await expectTheNextPollToGet('job-1')
  })

  it('gives it to a poll that waits already', async () => {
    const { released } = await goneWhileClaiming()
    const next = poll()
    await until(() => store.polls === 1)

    released()

    expect(JSON.parse((await next.answer).body).jobs).toMatchObject([{ id: 'job-1' }])
    expect(store.row('job-1').status).toBe(JobStatus.IN_PROGRESS)
  })
})
