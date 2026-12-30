// Stands in for the Stripe reads a target makes while handling a webhook:
// fetching one subscription, or listing a customer's subscriptions. It answers
// with the state each subscription has after the whole workload, which is what
// Stripe itself would say once every event has happened, however late the
// deliveries arrive.
// usage: node fake-stripe.mjs <trace.jsonl with the workload's events> <port>
import { readFileSync } from "node:fs";
import { createServer } from "node:http";

const [, , trace, port] = process.argv;
const latest = new Map(); // subscription id -> object, in order of first appearance
for (const line of readFileSync(trace, "utf8").split("\n")) {
  if (!line) continue;
  const object = JSON.parse(line).body?.data?.object;
  // Stripe sends these as null when unset; the workload's events leave them out.
  if (object?.object === "subscription") latest.set(object.id, { cancel_at: null, schedule: null, ...object });
}
if (latest.size === 0) throw new Error("no subscriptions in " + trace);
const newestFirst = [...latest.values()].reverse();

function answer(req) {
  const url = new URL(req.url, "http://127.0.0.1");
  if (req.method !== "GET") return;
  if (url.pathname === "/v1/subscriptions") {
    const data = newestFirst.filter((s) => s.customer === url.searchParams.get("customer"));
    return { object: "list", url: url.pathname, has_more: false, data };
  }
  return latest.get(url.pathname.match(/^\/v1\/subscriptions\/([^/]+)$/)?.[1]);
}

createServer((req, res) => {
  const body = answer(req);
  res.writeHead(body ? 200 : 404, { "content-type": "application/json" });
  if (body) return res.end(JSON.stringify(body));
  console.log("unhandled", req.method, req.url);
  res.end(JSON.stringify({ error: { type: "invalid_request_error", message: "not faked" } }));
}).listen(Number(port), "127.0.0.1");
