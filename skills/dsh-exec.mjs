import { Transform, pipeline } from 'node:stream'
import { deserialize, serialize } from 'node:v8'

// DSH protocol 1 sends length-prefixed node:v8 messages. Desktop rc.2
// embeds V8 15.2 (wire 16) but provisions Node 24 (wire 15) on Linux.
// Format 16 widens buffer lengths/offsets above 4 GiB. DSH's bounded
// messages use the same varints, and both ends can read format 15.
// Only translate outgoing frames from our own host registration.
export function node24Frames() {
  const parts = new Map()
  let pending = Buffer.alloc(0), limit = 64 * 1024, active
  function translate(payload) {
    if (payload[0] !== 0xff || payload[1] !== 16) return payload
    const copy = Buffer.from(payload)
    copy[1] = 15
    const frame = deserialize(copy)
    if (active === undefined) {
      active = frame?.type === 'request' && frame.method === 'auth' && frame.params?.protocol?.major === 1
      if (!active) return payload
      limit = frame.params.limits.maxFrameBytes
    }
    if (frame.type === 'cancel') parts.delete('false:' + frame.id)
    if (frame.type !== 'part') return copy
    // A split message has one nested header, only in its first part.
    // Parts may be interleaved. Stream data and subsequent bytes are opaque.
    const key = frame.reply + ':' + frame.id
    const offset = parts.get(key) || 0
    const next = offset + frame.data.byteLength
    if (next < frame.size) parts.set(key, next)
    else parts.delete(key)
    if (offset || frame.data[0] !== 0xff || frame.data[1] !== 16) return copy
    frame.data[1] = 15
    const encoded = serialize(frame)
    encoded[1] = 15
    return encoded
  }
  return new Transform({
    transform(chunk, _, done) {
      try {
        let bytes = pending.length ? Buffer.concat([pending, chunk]) : chunk
        while (active !== false && bytes.length >= 4) {
          const length = bytes.readUInt32BE()
          if (!length || length > limit) throw new Error('Invalid DSH execution frame size')
          if (bytes.length < length + 4) break
          const encoded = translate(bytes.subarray(4, length + 4))
          const header = Buffer.alloc(4)
          header.writeUInt32BE(encoded.length)
          this.push(header)
          this.push(encoded)
          bytes = bytes.subarray(4 + length)
        }
        if (active === false) { this.push(bytes); pending = Buffer.alloc(0) }
        else pending = bytes
        done()
      } catch (error) { done(error) }
    },
    flush(done) { done(pending.length ? new Error('Incomplete DSH execution frame') : null) },
  })
}

export function sshRegistry(registry) {
  if (serialize(null)[1] !== 16) return registry
  return {
    handle: name => registry.handle(name),
    register: (info, transport) => registry.register(info, {
      ...transport,
      async open(context) {
        const channel = await transport.open(context)
        const output = node24Frames()
        pipeline(output, channel.output, error => { if (error) channel.close() })
        return { ...channel, output }
      },
    }),
  }
}
