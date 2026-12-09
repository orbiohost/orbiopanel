"use client"

import {
  browserSupportsWebAuthn,
  startAuthentication,
  startRegistration,
  WebAuthnError,
  type PublicKeyCredentialCreationOptionsJSON,
  type PublicKeyCredentialRequestOptionsJSON,
} from "@simplewebauthn/browser"

import { useSyncExternalStore } from "react"

import { ApiError } from "@/lib/api/errors"

const noop = () => () => undefined
/** False during server rendering, so the first client render matches. */
export function useWebAuthnSupported(): boolean {
  return useSyncExternalStore(noop, browserSupportsWebAuthn, () => false)
}

type Options = { ceremony_id: string; public_key: Record<string, unknown> }

// The browser's own errors (user cancelled, timed out, no matching key) come
// back as one code the UI can translate; the details are not useful to users.
function mapError(e: unknown): never {
  if (e instanceof WebAuthnError || (e instanceof DOMException && e.name === "NotAllowedError")) {
    throw new ApiError(0, "passkey_cancelled")
  }
  throw new ApiError(0, "passkey_failed")
}

export async function getAssertion(opts: Options) {
  try {
    const credential = await startAuthentication({
      optionsJSON: opts.public_key as unknown as PublicKeyCredentialRequestOptionsJSON,
    })
    return { ceremony_id: opts.ceremony_id, credential: credential as unknown as Record<string, unknown> }
  } catch (e) {
    return mapError(e)
  }
}

export async function createCredential(opts: Options) {
  try {
    const credential = await startRegistration({
      optionsJSON: opts.public_key as unknown as PublicKeyCredentialCreationOptionsJSON,
    })
    return credential as unknown as Record<string, unknown>
  } catch (e) {
    return mapError(e)
  }
}
