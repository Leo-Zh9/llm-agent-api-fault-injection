// The same requests with no stutter involved: plain HTTP, psql and kill.
// For every request it (1) sends it twice and (2) for every table the request
// writes, stalls that write with a trigger, kills the server, restarts it and
// sends the request again. Then it sends the remaining requests and compares
// the state checks with their wanted values.
// usage: node plain.mjs <config.json> <schema.sql> <seed.json> <app-dir> <pg-bin> <pg-socket> <pg-port>
import { execFileSync, spawn } from "node:child_process"
import { readFileSync } from "node:fs"
import { build, requests, send } from "./client.mjs"

const [cfgPath, schema, seedPath, appDir, pgbin, sock, pgport] = process.argv.slice(2)
const cfg = JSON.parse(readFileSync(cfgPath))
const seed = JSON.parse(readFileSync(seedPath))
const pg = ["-h", sock, "-p", pgport, "-U", "postgres"]
const psql = (db, sql) =>
  execFileSync(`${pgbin}/psql`, [...pg, "-d", db, "-v", "ON_ERROR_STOP=1", "-qAtc", sql], { encoding: "utf8" }).trim()
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

const TABLES = ["capture", "payment", "payment_collection", "refund", "order_transaction", "order_credit_line", "order_change", "order_change_action", "order_summary", "order"]

psql("postgres", "DROP DATABASE IF EXISTS plain_tpl WITH (FORCE)")
psql("postgres", "CREATE DATABASE plain_tpl")
execFileSync(`${pgbin}/psql`, [...pg, "-d", "plain_tpl", "-v", "ON_ERROR_STOP=1", "-qf", schema], { stdio: ["ignore", "ignore", "inherit"] })

let n = 0
function clone() {
  const db = `plain_${++n}`
  psql("postgres", `CREATE DATABASE ${db} TEMPLATE plain_tpl`)
  return db
}
const drop = (db) => psql("postgres", `DROP DATABASE IF EXISTS ${db} WITH (FORCE)`)

// Servers still running, so a probe that gives up does not leave one behind.
const live = new Set()
const killAll = () => Promise.all([...live].map((kill) => kill()))
process.on("SIGTERM", () => killAll().then(() => process.exit(143)))

async function start(db) {
  const port = 8100 + (n % 800)
  const env = { ...process.env }
  for (const e of cfg.env) {
    const i = e.indexOf("=")
    env[e.slice(0, i)] = e
      .slice(i + 1)
      .replace("{DATABASE_URL}", `postgres://postgres@127.0.0.1:${pgport}/${db}?sslmode=disable`)
      .replace("{PORT}", String(port))
  }
  const proc = spawn("node", ["node_modules/@medusajs/cli/cli.js", "start", "-H", "127.0.0.1", "-p", String(port)], {
    cwd: appDir, env, detached: true, stdio: ["ignore", "ignore", "inherit"],
  })
  const exited = new Promise((r) => proc.on("exit", r))
  const base = `http://127.0.0.1:${port}`
  const kill = async () => {
    try {
      process.kill(-proc.pid, "SIGKILL")
    } catch {}
    await exited
    live.delete(kill)
  }
  live.add(kill)
  for (let i = 0; i < 900; i++) {
    try {
      if ((await fetch(`${base}/health`)).ok) return { base, kill }
    } catch {}
    await sleep(100)
  }
  await kill()
  throw new Error("server did not become healthy")
}

const evaluate = (db) => cfg.checks.state.map((c) => ({ name: c.name, want: c.want, got: Number(psql(db, c.sql)) }))
const rows = (db) =>
  psql(db, `SELECT 'payment ' || p.amount::int || ' capture ' || c.amount::int FROM capture c JOIN payment p ON p.id = c.payment_id WHERE c.deleted_at IS NULL
    UNION ALL SELECT 'payment ' || p.amount::int || ' captured_at ' || CASE WHEN captured_at IS NULL THEN 'null' ELSE 'set' END FROM payment p
    UNION ALL SELECT 'payment ' || p.amount::int || ' refund ' || r.amount::int || ' ' || r.status || CASE WHEN r.deleted_at IS NULL THEN '' ELSE ' (deleted)' END FROM refund r JOIN payment p ON p.id = r.payment_id
    UNION ALL SELECT 'order transaction ' || reference || ' ' || amount::int FROM order_transaction WHERE deleted_at IS NULL
    UNION ALL SELECT 'order credit line ' || amount::int || ' version ' || version FROM order_credit_line WHERE deleted_at IS NULL
    UNION ALL SELECT 'order change ' || change_type || ' ' || status || ' version ' || version FROM order_change WHERE deleted_at IS NULL
    ORDER BY 1`)

const show = (r) => `${r.status}${r.message ? " " + r.message : ""}`

async function rest(base, from) {
  const out = []
  for (let j = from; j < requests.length; j++) out.push(`  later request ${j + 1}: ${show(await send(base, seed, j))}`)
  return out
}

function verdict(db) {
  const bad = evaluate(db).filter((c) => c.got !== c.want)
  return bad.length
    ? [...bad.map((c) => `  WRONG ${c.name}: got ${c.got}, want ${c.want}`), "  rows:", ...rows(db).split("\n").map((l) => "    " + l)]
    : ["  every state check holds"]
}

// A refund that has nothing to do with the interrupted one: its own key.
async function refundOne(base, i) {
  const { path, headers } = build(seed, i)
  const res = await fetch(base + path, {
    method: "POST",
    headers: { ...headers, "Idempotency-Key": `new-${i}` },
    body: JSON.stringify({ amount: 1, idempotency_key: `new-${i}` }),
    signal: AbortSignal.timeout(30000),
  })
  const json = await res.json().catch(() => ({}))
  return { status: res.status, message: res.ok ? "" : json.message || "" }
}

// The (table, operation) pairs request i writes, in the order first written.
async function writes(i) {
  const db = clone()
  const s = await start(db)
  for (let j = 0; j < i; j++) await send(s.base, seed, j)
  psql(db, `CREATE TABLE _writes (id serial, tbl text, op text);
    CREATE FUNCTION _note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO _writes (tbl, op) VALUES (TG_TABLE_NAME, TG_OP); RETURN NULL; END $$;
    ${TABLES.map((t) => `CREATE TRIGGER _note AFTER INSERT OR UPDATE ON "${t}" FOR EACH ROW EXECUTE FUNCTION _note();`).join("\n")}`)
  await send(s.base, seed, i)
  const out = psql(db, "SELECT tbl || ' ' || op FROM _writes GROUP BY tbl, op ORDER BY min(id)")
  await s.kill()
  drop(db)
  return out ? out.split("\n").map((l) => l.split(" ")) : []
}

async function twice(i) {
  const db = clone()
  const s = await start(db)
  for (let j = 0; j < i; j++) await send(s.base, seed, j)
  const out = [`## request ${i + 1} sent twice`, `  first: ${show(await send(s.base, seed, i))}`, `  again: ${show(await send(s.base, seed, i))}`]
  out.push(...(await rest(s.base, i + 1)), ...verdict(db))
  await s.kill()
  drop(db)
  return out
}

async function killed(i, table, op, aged) {
  const db = clone()
  let s = await start(db)
  for (let j = 0; j < i; j++) await send(s.base, seed, j)
  psql(db, `CREATE FUNCTION _stall() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(600); RETURN NEW; END $$;
    CREATE TRIGGER _stall BEFORE ${op} ON "${table}" FOR EACH ROW EXECUTE FUNCTION _stall();`)
  let answered = null
  const first = send(s.base, seed, i).then((r) => (answered = r), () => (answered = { status: 0, message: "no response" }))
  let stalled = false
  for (let t = 0; t < 600 && !stalled && !answered; t++) {
    stalled = psql("postgres", `SELECT count(*) FROM pg_stat_activity WHERE datname = '${db}' AND wait_event = 'PgSleep'`) !== "0"
    if (!stalled) await sleep(50)
  }
  if (!stalled) {
    await s.kill()
    drop(db)
    return [`## request ${i + 1}: ${op} on ${table} was never reached`]
  }
  await s.kill()
  await first
  psql("postgres", `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${db}'`)
  await sleep(200)
  psql(db, `DROP TRIGGER _stall ON "${table}"; DROP FUNCTION _stall();`)
  s = await start(db)
  const out = [`## request ${i + 1} (${requests[i].action} ${requests[i].amount ?? "full"}): server killed during ${op} on ${table}, restarted${aged ? ", pending refunds aged 20 minutes" : ""}`]
  if (aged) psql(db, "UPDATE refund SET created_at = now() - interval '20 minutes', updated_at = now() - interval '20 minutes' WHERE status = 'pending'")
  out.push(`  same request again: ${show(await send(s.base, seed, i))}`)
  if (requests[i].action === "refund") out.push(`  a new refund of 1 on the same payment: ${show(await refundOne(s.base, i))}`)
  out.push(...(await rest(s.base, i + 1)), ...verdict(db))
  await s.kill()
  drop(db)
  return out
}

console.log("# plain requests, no stutter\n")
{
  const db = clone()
  const s = await start(db)
  console.log("## all requests once\n" + (await rest(s.base, 0)).join("\n"))
  console.log(verdict(db).join("\n"))
  console.log("  rows:\n" + rows(db).split("\n").map((l) => "    " + l).join("\n"))
  await s.kill()
  drop(db)
}
for (let i = 0; i < requests.length; i++) {
  const attempt = async (f) => {
    try {
      console.log((await f()).join("\n"))
    } catch (e) {
      console.log(`## request ${i + 1}: probe error: ${e.message}`)
      await killAll()
    }
  }
  await attempt(() => twice(i))
  let pairs = []
  await attempt(async () => {
    pairs = await writes(i)
    return [`## request ${i + 1} writes, in order: ${pairs.map((p) => p.join(" ")).join(", ")}`]
  })
  for (const [table, op] of pairs) {
    await attempt(() => killed(i, table, op, false))
    if (requests[i].action === "refund") await attempt(() => killed(i, table, op, true))
  }
}
