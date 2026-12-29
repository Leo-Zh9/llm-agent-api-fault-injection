// The admin capture and refund requests of requests.json, as an admin client
// sends them: one idempotency key per action, in the header and, for refunds,
// in the body field the API documents.
import { readFileSync } from "node:fs"

export const requests = JSON.parse(readFileSync(new URL("requests.json", import.meta.url)))

export function build(seed, i) {
  const r = requests[i]
  const key = `op-${i + 1}`
  const body = {}
  if (r.amount) body.amount = r.amount
  if (r.action === "refund") body.idempotency_key = key
  return {
    path: `/admin/payments/${seed.payments[r.payment]}/${r.action}`,
    headers: {
      Authorization: `Bearer ${seed.token}`,
      "Content-Type": "application/json",
      "Idempotency-Key": key,
    },
    body: JSON.stringify(body),
  }
}

export async function send(base, seed, i) {
  const { path, headers, body } = build(seed, i)
  const res = await fetch(base + path, { method: "POST", headers, body, signal: AbortSignal.timeout(30000) })
  const json = await res.json().catch(() => ({}))
  return { status: res.status, message: res.ok ? "" : json.message || "" }
}
