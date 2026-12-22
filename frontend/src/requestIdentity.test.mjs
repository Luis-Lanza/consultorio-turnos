import test from 'node:test'
import assert from 'node:assert/strict'
import { createRequestIdentity, loadPendingRequest, selectRequest } from './requestIdentity.ts'

test('LAN identity uses 16 random bytes without randomUUID', () => {
  let calls = 0
  const crypto = { getRandomValues(bytes) { calls++; assert.equal(bytes.length, 16); bytes.set(Array.from({length:16}, (_, i) => i)); return bytes } }
  assert.equal(createRequestIdentity(crypto), '000102030405060708090a0b0c0d0e0f')
  assert.equal(calls, 1)
  assert.throws(() => createRequestIdentity({}), /generador seguro/)
})
test('reload validates pending and preserves original identity and type', () => {
  const original = {type:'CONTROL',requestId:'old-uuid_123'}
  const pending = loadPendingRequest(JSON.stringify(original))
  assert.deepEqual(pending, original)
  assert.equal(selectRequest(pending, undefined), pending)
  assert.throws(() => selectRequest(pending, 'CONSULTA NUEVA'), /pendiente/)
  assert.throws(() => selectRequest(pending, 'CONTROL'), /pendiente/)
  assert.equal(loadPendingRequest(null), null)
  assert.throws(() => selectRequest(null, undefined), /pendiente/)
})
test('bad saved data fails closed rather than creating another ticket', () => {
  for (const saved of ['{', 'null', '[]', '{}', '{"type":"OTHER","requestId":"a"}', '{"type":"CONTROL","requestId":""}', '{"type":"CONTROL","requestId":"a","extra":1}']) {
    assert.throws(() => loadPendingRequest(saved), /solicitud pendiente/)
  }
})
test('new selection creates the selected type with a secure identity', () => {
  const crypto = {getRandomValues(bytes) {bytes.fill(255); return bytes}}
  assert.deepEqual(selectRequest(null, 'CONSULTA NUEVA', crypto), {type:'CONSULTA NUEVA',requestId:'f'.repeat(32)})
})
