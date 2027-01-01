import test from 'node:test'
import assert from 'node:assert/strict'
import { deserialize, serialize } from 'node:v8'
import { buffer } from 'node:stream/consumers'
import { node24Frames, sshRegistry } from './dsh-exec.mjs'

const encode = (value, wire = 16) => {
  const data = serialize(value)
  data[1] = wire
  return data
}
const packet = (value, wire) => {
  const data = encode(value, wire), header = Buffer.alloc(4)
  header.writeUInt32BE(data.length)
  return Buffer.concat([header, data])
}
const auth = { type: 'request', method: 'auth', id: 1, params: { protocol: { major: 1 }, limits: { maxFrameBytes: 8192 } } }

test('Desktop and Node interoperate across fragmented writes, interleaved messages and binary file streams', async () => {
  const parts = [2, 3].map(id => {
    const message = { type: 'request', method: 'run', id, params: { label: '远程工作区', data: Buffer.from([255, 16, 0, id]) } }
    const data = encode(message), cut = data.indexOf(Buffer.from([255, 16, 0, id]))
    assert(cut > 2)
    const part = chunk => ({ type: 'part', id, reply: false, size: data.length, data: chunk })
    return [part(data.subarray(0, cut)), part(data.subarray(cut)), message]
  })
  const file = { type: 'stream', id: 4, reply: false, data: Buffer.from([255, 16, 255, 16]) }
  const bytes = Buffer.concat([auth, parts[0][0], parts[1][0], file, parts[1][1], parts[0][1]].map(frame => packet(frame)))
  const stream = node24Frames(), result = buffer(stream)
  stream.write(bytes.subarray(0, 2))
  stream.write(bytes.subarray(2, 38))
  stream.end(bytes.subarray(38))
  const output = await result, frames = []
  for (let index = 0; index < output.length;) {
    const size = output.readUInt32BE(index)
    assert.equal(output[index + 5], 15)
    frames.push(deserialize(output.subarray(index + 4, index + 4 + size)))
    index += 4 + size
  }
  assert.deepEqual(frames[0], auth)
  assert.deepEqual(frames[3], file)
  for (const [first, , message] of parts) {
    const joined = Buffer.concat(frames.filter(frame => frame.id === first.id).map(frame => frame.data))
    assert.equal(joined[1], 15)
    assert.deepEqual(deserialize(joined), message)
  }
  assert.deepEqual(bytes.subarray(4, 6), Buffer.from([255, 16]))
})

test('native Node hosts need no wrapper and incomplete or oversized execution frames fail closed', async () => {
  const registry = {}
  if (serialize(null)[1] === 15) assert.equal(sshRegistry(registry), registry)
  for (const data of [Buffer.from([0, 0, 1]), Buffer.from([0, 1, 0, 1]), Buffer.from([0, 0, 0, 0])]) {
    const stream = node24Frames(), result = buffer(stream)
    stream.end(data)
    await assert.rejects(result, /frame/)
  }
  const other = packet({ ...auth, params: { protocol: { major: 2 } } })
  const stream = node24Frames(), result = buffer(stream)
  stream.end(other)
  assert.deepEqual(await result, other)
})
