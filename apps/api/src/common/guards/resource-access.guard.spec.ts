/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { ForbiddenException, Logger, NotFoundException, ServiceUnavailableException } from '@nestjs/common'
import { EntityNotFoundError, QueryFailedError } from 'typeorm'
import { ResourceAccessGuard } from './resource-access.guard'
import { InvalidAuthenticationContextException } from '../exceptions/invalid-authentication-context.exception'

describe('ResourceAccessGuard', () => {
  class Guard extends ResourceAccessGuard {
    canActivate = async () => true
    answerTo(error: unknown): unknown {
      try {
        this.handleResourceAccessError(error, { error: jest.fn() } as unknown as Logger, 'Sandbox not found')
      } catch (answer) {
        return answer
      }
    }
  }
  const answerTo = (error: unknown) => new Guard().answerTo(error)
  const postgres = (code: string, message = code) =>
    new QueryFailedError('SELECT 1', [], Object.assign(new Error(message), { code }))

  it.each([
    ['there is none', new NotFoundException('Region not found')],
    ['the repository found none', new EntityNotFoundError('Sandbox', {})],
    ['it belongs to somebody else', new ForbiddenException()],
    ['the caller is of another kind', new InvalidAuthenticationContextException()],
    ['the id cannot be one', postgres('22P02', 'invalid input syntax for type uuid: "x"')],
  ])('says "not found" when %s', (_, error) => {
    expect(answerTo(error)).toEqual(new NotFoundException('Sandbox not found'))
  })

  it.each([
    ['the database cannot be reached', new Error('connect ECONNREFUSED 10.0.0.5:5432')],
    ['no connection is free', new Error('timeout exceeded when trying to connect')],
    ['the database shuts down', postgres('57P01')],
    ['the database starts up', postgres('57P03')],
    ['the database has no connection left', postgres('53300')],
    [
      'the connection breaks off',
      new QueryFailedError('SELECT 1', [], new Error('Connection terminated unexpectedly')),
    ],
    ['the cache fails', new Error('Reached the max retries per request limit')],
    ['an upstream service fails', new ServiceUnavailableException()],
  ])('does not say "not found" when %s', (_, error) => {
    const answer = answerTo(error)
    expect(answer).toBeInstanceOf(ServiceUnavailableException)
    expect((answer as Error).message).not.toMatch(/ECONNREFUSED|10\.0\.0\.5|not found/)
  })
})
