/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { SnapshotManager } from './snapshot.manager'

// 0G: the deactivation cron's query with SNAPSHOT_DEACTIVATION_TIMEOUT_MINUTES.
describe('SnapshotManager.deactivateOldSnapshots', () => {
  function run(configured: number | undefined) {
    const conditions: string[] = []
    const qb: any = {
      leftJoin: () => qb,
      where: (sql: string) => (conditions.push(sql), qb),
      andWhere: (sql: string) => (conditions.push(sql), qb),
      take: () => qb,
      getMany: async () => [],
    }
    const manager = Object.create(SnapshotManager.prototype)
    manager.activeJobs = new Set()
    manager.logger = { debug: jest.fn(), log: jest.fn(), warn: jest.fn(), error: jest.fn() }
    manager.redisLockProvider = { lock: async () => true, unlock: async () => undefined }
    manager.configService = {
      get: (key: string) => (key === 'snapshotDeactivationTimeoutMinutes' ? configured : undefined),
    }
    manager.snapshotRepository = { createQueryBuilder: () => qb }
    return { conditions, done: manager.deactivateOldSnapshots().then(() => manager.logger.error) }
  }

  it('with 0, considers only organizations with their own timeout', async () => {
    const { conditions, done } = run(0)
    expect(await done).not.toHaveBeenCalled()
    expect(conditions).toContain('org."snapshot_deactivation_timeout_minutes" IS NOT NULL')
    expect(conditions.join('\n')).not.toContain('COALESCE')
  })

  it.each([
    [20160, 20160],
    [60, 60],
    [undefined, 20160],
  ])('with %p, falls back to %p minutes', async (configured, minutes) => {
    const { conditions, done } = run(configured)
    expect(await done).not.toHaveBeenCalled()
    expect(conditions.join('\n')).toContain(`COALESCE(org."snapshot_deactivation_timeout_minutes", ${minutes})`)
    expect(conditions).not.toContain('org."snapshot_deactivation_timeout_minutes" IS NOT NULL')
  })
})
