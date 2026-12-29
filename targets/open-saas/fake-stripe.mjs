// Stands in for the one Stripe call open-saas makes while handling a webhook:
// listing a customer's subscriptions. It answers with the state each
// subscription has after the whole workload, which is what Stripe itself would
// say once every event has happened, however late the deliveries arrive.
// usage: node fake-stripe.mjs <trace.jsonl with the workload's events> <port>
import { readFileSync } from "node:fs";
import { createServer } from "node:http";

const [, , trace, port] = process.argv;
const latest = new Map(); // subscription id -> object, in order of first appearance
for (const line of readFileSync(trace, "utf8").split("\n")) {
  if (!line) continue;
  const object = JSON.parse(line).body?.data?.object;
  if (object?.object === "subscription") latest.set(object.id, object);
}
if (latest.size === 0) throw new Error("no subscriptions in " + trace);
const newestFirst = [...latest.values()].reverse();

createServer((req, res) => {
  const url = new URL(req.url, "http://127.0.0.1");
  const known = req.method === "GET" && url.pathname === "/v1/subscriptions";
  res.writeHead(known ? 200 : 404, { "content-type": "application/json" });
  if (!known) {
    console.log("unhandled", req.method, url.pathname);
    return res.end(JSON.stringify({ error: { type: "invalid_request_error", message: "not faked" } }));
  }
  const data = newestFirst.filter((s) => s.customer === url.searchParams.get("customer"));
  res.end(JSON.stringify({ object: "list", url: url.pathname, has_more: false, data }));
}).listen(Number(port), "127.0.0.1");
