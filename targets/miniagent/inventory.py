"""The multi-item inventory environment: app.py with MINIAGENT_ENV=inventory.

One approved shipment must lower the stock of every item, record the shipment
with its lines, and queue a receipt, all or nothing.
"""

import json
import os

from langchain_core.runnables import RunnableConfig
from langchain_core.tools import tool
from langgraph.types import interrupt
from typing_extensions import TypedDict

VARIANTS = {
    "ship-no-claim",  # approval checked with SELECT, then acted on: double-click ships twice
    "claim-before-ship",  # approval claimed in one commit, shipment in the next: a crash loses it
    "stock-before-claim",  # each item's stock lowered in its own commit first: a retry lowers it again
    "receipt-after-ship",  # the receipt is queued in a later commit: a crash loses it
}


class Item(TypedDict):
    sku: str
    qty: int


def schema():
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "inventory.sql")) as f:
        return f.read()


def tools(pool, bug):
    @tool
    def check_stock(skus: list[str]) -> str:
        """Look up how many of each item are on hand."""
        with pool.connection() as c:
            rows = c.execute("SELECT sku, on_hand FROM stock WHERE sku = ANY(%s) ORDER BY sku", (skus,)).fetchall()
        return json.dumps(rows)

    @tool
    def ship_order(order_id: int, items: list[Item], config: RunnableConfig) -> str:
        """Ship the items of an order. A human must approve it first."""
        thread = config["configurable"]["thread_id"]
        key = (thread, order_id)
        where = " WHERE thread_id = %s AND order_number = %s"
        with pool.connection() as c:
            if not c.execute("SELECT 1 FROM pick_approvals" + where, key).fetchone():
                c.execute("INSERT INTO pick_approvals (thread_id, order_number) VALUES (%s, %s)", key)
        if interrupt({"action": "ship_order", "order_id": order_id, "items": items}) != "approve":
            with pool.connection() as c:
                c.execute("UPDATE pick_approvals SET status = 'rejected'" + where + " AND status = 'pending'", key)
            return json.dumps({"shipped": False, "reason": "rejected"})

        claim = "UPDATE pick_approvals SET status = 'approved'" + where + " AND status = 'pending' RETURNING id"

        def lower(c):
            for i in sorted(items, key=lambda i: i["sku"]):
                c.execute("UPDATE stock SET on_hand = on_hand - %s WHERE sku = %s", (i["qty"], i["sku"]))

        def record(c, approval):
            shipment = c.execute(
                "INSERT INTO shipments (approval_id, order_number) VALUES (%s, %s) RETURNING id", (approval, order_id)
            ).fetchone()["id"]
            for i in items:
                c.execute("INSERT INTO shipment_lines (shipment_id, sku, qty) VALUES (%s, %s, %s)", (shipment, i["sku"], i["qty"]))

        def receipt(c):
            c.execute("INSERT INTO outbox (kind, order_number) VALUES ('shipment_receipt', %s)", (order_id,))

        with pool.connection() as c:
            if bug == "ship-no-claim":
                row = c.execute("SELECT id, status FROM pick_approvals" + where, key).fetchone()
                if row["status"] != "pending":
                    return json.dumps({"shipped": False, "reason": "already handled"})
                with c.transaction():
                    lower(c)
                    record(c, row["id"])
                    receipt(c)
                    c.execute("UPDATE pick_approvals SET status = 'approved' WHERE id = %s", (row["id"],))
                return json.dumps({"shipped": True})
            if bug == "stock-before-claim":
                if c.execute("SELECT 1 FROM pick_approvals" + where + " AND status = 'pending'", key).fetchone():
                    lower(c)  # autocommit: one commit per item
            if bug == "claim-before-ship":
                claimed = c.execute(claim, key).fetchone()
            with c.transaction():
                if bug != "claim-before-ship":
                    claimed = c.execute(claim, key).fetchone()
                if not claimed:
                    return json.dumps({"shipped": False, "reason": "already handled"})
                if bug != "stock-before-claim":
                    lower(c)
                record(c, claimed["id"])
                if bug != "receipt-after-ship":
                    receipt(c)
            if bug == "receipt-after-ship":
                receipt(c)
        return json.dumps({"shipped": True})

    return [check_stock, ship_order]
