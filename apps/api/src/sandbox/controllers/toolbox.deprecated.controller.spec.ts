/*
 * Copyright Daytona Platforms Inc.
 * SPDX-License-Identifier: AGPL-3.0
 */

import { createServer, IncomingHttpHeaders, request, RequestListener, Server } from 'http'
import { AddressInfo } from 'net'
import express from 'express'
import { ToolboxController } from './toolbox.deprecated.controller'
import { ToolboxService } from '../services/toolbox.deprecated.service'
import { SandboxState } from '../enums/sandbox-state.enum'

type Asked = { method: string; path: string; headers: IncomingHttpHeaders; body: string }
type Answered = { status: number; headers: IncomingHttpHeaders; body: string }

// 0G: what answers a toolbox request runs in the sandbox and belongs to whoever uses it. It sees none of the
// platform's credentials, and the API does not go where it points.
describe('ToolboxController', () => {
  const servers: Server[] = []
  let runner: { url: string; asked: Asked[] }
  let elsewhere: { url: string; asked: Asked[] }
  let api: string
  let answer: RequestListener

  async function listen(handler: RequestListener): Promise<string> {
    const server = createServer(handler)
    servers.push(server)
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
    return `http://127.0.0.1:${(server.address() as AddressInfo).port}`
  }

  async function recording(respond: RequestListener): Promise<{ url: string; asked: Asked[] }> {
    const asked: Asked[] = []
    const url = await listen((req, res) => {
      const chunks: Buffer[] = []
      req.on('data', (chunk) => chunks.push(chunk))
      req.on('end', () => {
        asked.push({ method: req.method, path: req.url, headers: req.headers, body: Buffer.concat(chunks).toString() })
        respond(req, res)
      })
    })
    return { url, asked }
  }

  function call(method: string, path: string, headers: Record<string, string> = {}, body?: string): Promise<Answered> {
    return new Promise((resolve, reject) => {
      const req = request(`${api}/api/toolbox/sandbox-1/toolbox${path}`, {
        method,
        headers: { authorization: 'Bearer key-of-the-caller', ...headers },
      })
      req.on('error', reject)
      req.on('response', (res) => {
        const chunks: Buffer[] = []
        res.on('data', (chunk) => chunks.push(chunk))
        res.on('end', () =>
          resolve({ status: res.statusCode, headers: res.headers, body: Buffer.concat(chunks).toString() }),
        )
      })
      req.end(body)
    })
  }

  beforeEach(async () => {
    answer = (_, res) => res.writeHead(200, { 'content-type': 'application/json' }).end('{"from":"the sandbox"}')
    runner = await recording((req, res) => answer(req, res))
    elsewhere = await recording((_, res) => res.end('{"from":"elsewhere"}'))

    const service = new ToolboxService(
      { findOne: async () => ({ id: 'sandbox-1', runnerId: 'runner-1', state: SandboxState.STARTED }) } as any,
      { lock: async () => false } as any,
      {} as any,
      { findOneOrFail: async () => ({ apiKey: 'key-of-the-runner', proxyUrl: runner.url }) } as any,
    )
    const controller = new ToolboxController(service, { get: async () => null, set: async () => 'OK' } as any)
    const app = express()
    app.use(express.json())
    const at = '/api/toolbox/:sandboxId/toolbox'
    app.get(`${at}/files/download`, (req, res, next) => controller.downloadFile(req as any, res, next))
    app.post(`${at}/files/upload`, (req, res, next) => controller.uploadFile(req as any, res, next))
    app.post(`${at}/files/bulk-upload`, (req, res, next) => controller.uploadFiles(req as any, res, next))
    app.post(`${at}/git/add`, (req, res, next) => controller.gitAddFiles(req as any, res, next))
    app.post(`${at}/process/execute`, async (req, res) => {
      try {
        res.json(await controller.executeCommand(req.params.sandboxId, req.body))
      } catch (error) {
        res.status(error.getStatus()).json(error.getResponse())
      }
    })
    api = await listen(app)
  })

  afterEach(async () => {
    await Promise.all(servers.splice(0).map((server) => new Promise((resolve) => server.close(resolve))))
  })

  it("hands a request on with the runner's key and without the caller's", async () => {
    const got = await call('GET', '/files/download?path=a%20b', { 'x-other': 'stays' })

    expect(got).toMatchObject({ status: 200, body: '{"from":"the sandbox"}' })
    const [asked] = runner.asked
    expect(asked.path).toBe('/sandboxes/sandbox-1/toolbox/files/download?path=a%20b')
    expect(asked.headers['x-daytona-authorization']).toBe('Bearer key-of-the-runner')
    expect(asked.headers['x-other']).toBe('stays')
    expect(JSON.stringify(asked.headers)).not.toContain('key-of-the-caller')
  })

  it('hands a JSON body and a file on', async () => {
    const json = '{"path":"repo","files":["a"]}'
    await call('POST', '/git/add', { 'content-type': 'application/json' }, json)
    const file = '--x\r\ncontent-disposition: form-data; name="file"\r\n\r\n' + 'z'.repeat(300_000) + '\r\n--x--\r\n'
    const type = 'multipart/form-data; boundary=x'
    await call('POST', '/files/upload?path=a', { 'content-type': type }, file)
    await call('POST', '/files/bulk-upload', { 'content-type': type }, file)

    expect(runner.asked.map((a) => JSON.stringify(a.body))).toEqual([json, file, file].map((b) => JSON.stringify(b)))
    for (const asked of runner.asked) {
      expect(asked.headers['x-daytona-authorization']).toBe('Bearer key-of-the-runner')
      expect(JSON.stringify(asked.headers)).not.toContain('key-of-the-caller')
    }
  })

  it('takes an upload that asks first whether it may come', async () => {
    const file = '--x\r\ncontent-disposition: form-data; name="file"\r\n\r\nhello\r\n--x--\r\n'
    const got = await call(
      'POST',
      '/files/upload?path=a',
      { 'content-type': 'multipart/form-data; boundary=x', expect: '100-continue' },
      file,
    )

    expect(got.status).toBe(200)
    expect(runner.asked).toMatchObject([
      { body: file, headers: { 'x-daytona-authorization': 'Bearer key-of-the-runner' } },
    ])
    expect(JSON.stringify(runner.asked[0].headers)).not.toContain('key-of-the-caller')
  })

  it.each([301, 302, 303, 307, 308])(
    'gives a redirect (%i) back to the caller instead of following it',
    async (code) => {
      answer = (_, res) => res.writeHead(code, { location: `${elsewhere.url}/secret` }).end()

      expect(await call('GET', '/files/download?path=a')).toMatchObject({
        status: code,
        headers: { location: `${elsewhere.url}/secret` },
      })
      const json = { 'content-type': 'application/json' }
      expect((await call('POST', '/git/add', json, '{"path":"repo","files":["a"]}')).status).toBe(code)
      const executed = await call('POST', '/process/execute', json, '{"command":"ls"}')
      expect(executed.status).toBe(code)
      expect(executed.body).not.toContain('elsewhere')

      expect(runner.asked).toHaveLength(3)
      expect(elsewhere.asked).toEqual([])
    },
  )

  it('runs a command', async () => {
    answer = (_, res) =>
      res.writeHead(200, { 'content-type': 'application/json' }).end('{"exitCode":0,"result":"a file"}')

    const got = await call('POST', '/process/execute', { 'content-type': 'application/json' }, '{"command":"ls"}')

    expect(got.status).toBe(200)
    expect(got.body).toContain('a file')
    expect(runner.asked).toMatchObject([
      { method: 'POST', path: '/sandboxes/sandbox-1/toolbox/process/execute', body: '{"command":"ls"}' },
    ])
    // The only header that every version of the runner takes off again.
    expect(runner.asked[0].headers).toMatchObject({ 'x-daytona-authorization': 'Bearer key-of-the-runner' })
    expect(runner.asked[0].headers).not.toHaveProperty('authorization')
  })
})
