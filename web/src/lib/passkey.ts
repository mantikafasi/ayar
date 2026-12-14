// Passkeys: turn the server's WebAuthn options into browser calls and back.
import { api, setSession, type Me } from './api'

const toBuf = (s: string) => {
  const b64 = s.replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((s.length + 3) % 4)
  return Uint8Array.from(atob(b64), (c) => c.charCodeAt(0)).buffer
}
const toB64 = (b: ArrayBuffer | null) => {
  if (!b) return null
  let s = ''
  new Uint8Array(b).forEach((x) => (s += String.fromCharCode(x)))
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

export const passkeysSupported = () => typeof window !== 'undefined' && !!window.PublicKeyCredential

function cancelled(e: unknown) {
  return e instanceof DOMException && (e.name === 'NotAllowedError' || e.name === 'AbortError')
}

export class PasskeyCancelled extends Error {}

export async function addPasskey(name: string) {
  const opts = await api<any>('POST', '/me/passkeys/begin')
  const pk = opts.publicKey
  pk.challenge = toBuf(pk.challenge)
  pk.user.id = toBuf(pk.user.id)
  for (const c of pk.excludeCredentials ?? []) c.id = toBuf(c.id)
  let cred: PublicKeyCredential
  try {
    cred = (await navigator.credentials.create({ publicKey: pk })) as PublicKeyCredential
  } catch (e) {
    if (cancelled(e)) throw new PasskeyCancelled('cancelled')
    throw e
  }
  const r = cred.response as AuthenticatorAttestationResponse
  const body = {
    id: cred.id,
    rawId: toB64(cred.rawId),
    type: cred.type,
    response: {
      clientDataJSON: toB64(r.clientDataJSON),
      attestationObject: toB64(r.attestationObject),
      transports: r.getTransports?.() ?? [],
    },
  }
  return api('POST', '/me/passkeys/finish?name=' + encodeURIComponent(name), body)
}

export async function signInWithPasskey(): Promise<Me> {
  const opts = await api<any>('POST', '/passkey/begin')
  const pk = opts.publicKey
  pk.challenge = toBuf(pk.challenge)
  for (const c of pk.allowCredentials ?? []) c.id = toBuf(c.id)
  let cred: PublicKeyCredential
  try {
    cred = (await navigator.credentials.get({ publicKey: pk })) as PublicKeyCredential
  } catch (e) {
    if (cancelled(e)) throw new PasskeyCancelled('cancelled')
    throw e
  }
  const r = cred.response as AuthenticatorAssertionResponse
  const m = await api<Me>('POST', '/passkey/finish', {
    id: cred.id,
    rawId: toB64(cred.rawId),
    type: cred.type,
    response: {
      clientDataJSON: toB64(r.clientDataJSON),
      authenticatorData: toB64(r.authenticatorData),
      signature: toB64(r.signature),
      userHandle: toB64(r.userHandle),
    },
  })
  setSession(m)
  return m
}
