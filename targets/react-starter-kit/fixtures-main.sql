-- Labelled fixture for react-starter-kit since billing moved to organizations:
-- five organizations that each already have a Stripe customer, the state an
-- organization reaches when its first checkout creates the customer.
INSERT INTO organization (id, name, slug, stripe_customer_id) VALUES
  ('org_team1', 'Team 1', 'team-1', 'cus_team1'),
  ('org_team2', 'Team 2', 'team-2', 'cus_team2'),
  ('org_team3', 'Team 3', 'team-3', 'cus_team3'),
  ('org_team4', 'Team 4', 'team-4', 'cus_team4'),
  ('org_team5', 'Team 5', 'team-5', 'cus_team5');
