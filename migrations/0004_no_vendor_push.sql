-- Principle 10 (spec §1): no third party inside the protocol. Every push
-- subscription stored before this came from a browser, and browsers can only
-- subscribe through their vendor's push service (Google, Mozilla, Apple,
-- Microsoft). Drop them all; devices can subscribe again through the
-- operator's own distributor (HCP_PUSH_HOSTS).
DELETE FROM push_subscriptions;
