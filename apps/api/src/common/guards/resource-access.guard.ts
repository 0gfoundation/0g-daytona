/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import {
  CanActivate,
  ExecutionContext,
  HttpException,
  HttpStatus,
  Logger,
  NotFoundException,
  ServiceUnavailableException,
} from '@nestjs/common'
import { EntityNotFoundError, QueryFailedError } from 'typeorm'

/**
 *  Base class for guards that validate that the current request is authenticated with an auth context type that has access to the requested resource.
 */
export abstract class ResourceAccessGuard implements CanActivate {
  abstract canActivate(context: ExecutionContext): Promise<boolean>

  /**
   * Handles resource access errors by logging the error and throwing a NotFoundException, or a
   * ServiceUnavailableException when it could not be found out whether the caller has access.
   * @param error - The error to handle.
   * @param logger - The logger to use.
   * @param notFoundMessage - The message to use in the NotFoundException.
   */
  protected handleResourceAccessError(error: unknown, logger: Logger, notFoundMessage: string): never {
    if (!(error instanceof NotFoundException) && !(error instanceof EntityNotFoundError)) {
      logger.error(error)
    }
    // 0G: "not found" is final to a client. It must not hear that while, say, the database is away for a moment.
    if (!this.isAnswer(error)) {
      throw new ServiceUnavailableException('Access to the resource could not be checked, try again')
    }
    throw new NotFoundException(notFoundMessage)
  }

  /** Whether the lookup came to an end: there is no such resource, it is somebody else's, or the ID cannot be one. */
  private isAnswer(error: unknown): boolean {
    if (error instanceof HttpException) {
      return error.getStatus() < HttpStatus.INTERNAL_SERVER_ERROR
    }
    if (error instanceof QueryFailedError) {
      // SQLSTATE class 22, e.g. "invalid input syntax for type uuid"
      return String(error.driverError?.code).startsWith('22')
    }
    return error instanceof EntityNotFoundError
  }
}
