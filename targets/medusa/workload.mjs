// Records the trace: usage: node workload.mjs <seed.json> <base-url>
import { readFileSync } from "node:fs"
import { requests, send } from "./client.mjs"

const seed = JSON.parse(readFileSync(process.argv[2]))
for (let i = 0; i < requests.length; i++) {
  const r = await send(process.argv[3], seed, i)
  console.log(`request ${i + 1}: ${r.status} ${r.message}`)
  if (r.status !== 200) process.exit(1)
}
