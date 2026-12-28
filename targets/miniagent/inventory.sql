CREATE TABLE IF NOT EXISTS stock (
  sku     text PRIMARY KEY,
  on_hand integer NOT NULL
);
CREATE TABLE IF NOT EXISTS pick_approvals (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  thread_id    text NOT NULL,
  order_number integer NOT NULL REFERENCES orders(number),
  status       text NOT NULL DEFAULT 'pending'
);
CREATE TABLE IF NOT EXISTS shipments (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  approval_id  uuid NOT NULL REFERENCES pick_approvals(id),
  order_number integer NOT NULL REFERENCES orders(number),
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS shipment_lines (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  shipment_id uuid NOT NULL REFERENCES shipments(id),
  sku         text NOT NULL REFERENCES stock(sku),
  qty         integer NOT NULL
);
INSERT INTO stock (sku, on_hand) VALUES ('CAB', 20), ('GAD', 5), ('WID', 10) ON CONFLICT DO NOTHING;
