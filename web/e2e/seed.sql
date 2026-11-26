-- Deterministic fixture for the end-to-end run (web/e2e/compose.yaml).
--
-- The app runs with TICKTRACE_NO_MONITOR=1, so nothing probes or polls the
-- seeded hosts (".invalid" names, which never resolve) and nothing rewrites
-- these rows. Times are relative to the moment of seeding.
--
-- Server 1 "Meinberg LANTIME": NTP samples every 64 s over the last hour with
--   a 10-minute gap, an SNMP target with a snapshot (identifiers and
--   position hidden), refclock offset metrics, request rates, Δ vs the
--   reference, status synchronized with an offset limit within uncertainty.
-- Server 2 "Reference": the reference server, samples without a gap, no
--   SNMP target, status outside its δ limit (policy).
-- Server 3 "Second": another public non-reference server, no SNMP, with Δ
--   vs the reference and its own 10-epoch gap (i = 35…44) at a different
--   time than server 1's, so the /compare overlay shows two series whose
--   points interleave with each other's gaps.

BEGIN;

-- e0 is the newest complete 64 s epoch. Sample i belongs to epoch e0 − i and
-- lies 3 s after that epoch's start, inside the comparer's 10 s window; t0
-- is the newest sample's time. Both servers are probed every epoch
-- (interval_s 64), so the 64 s spacing is their real cadence.
CREATE TEMP TABLE seed_now ON COMMIT DROP AS
SELECT e0, to_timestamp(e0 * 64 + 3) AS t0
FROM (SELECT floor(extract(epoch FROM now()) / 64)::bigint - 1 AS e0) x;

INSERT INTO server (id, host, port, label, enabled, public, is_reference, interval_s,
                    limit_offset_ns, limit_delay_ns)
OVERRIDING SYSTEM VALUE VALUES
  (1, 'ntp1.e2e.invalid', 123, 'Meinberg LANTIME', true, true, false, 64, 500000, NULL),
  (2, 'ntp2.e2e.invalid', 123, 'Reference', true, true, true, 64, NULL, 500000),
  (3, 'ntp3.e2e.invalid', 123, 'Second', true, true, false, 64, NULL, NULL);

CREATE TEMP TABLE seed_epoch ON COMMIT DROP AS
SELECT i, e0 - i AS epoch, ((e0 - i) * 64 + 3)::bigint * 1000000000 AS ns,
       to_timestamp((e0 - i) * 64 + 3) AS ts
FROM seed_now, generate_series(0, 52) AS i;

-- Server 1: i = 20…29 is missing (the gap). The newest sample (i = 0) has
-- θ = 123456 ns, δ = 1.2 ms and u = δ/2 = 600 µs (the collector's
-- uncertainty), root distance 0/2 + 15259 ns.
INSERT INTO ntp_sample (t, t_ns, server_id, epoch, addr, offset_ns, delay_ns, uncertainty_ns,
                        root_delay_ns, root_disp_ns, stratum, li, refid, unsync, tx_src, rx_src)
SELECT ts, ns, 1, epoch, '192.0.2.10',
       123456 + (i % 5) * 1000, 1200000 + (i % 3) * 10000, (1200000 + (i % 3) * 10000) / 2,
       0, 15259, 1, 0, '\x47505300'::bytea, false, 'kernel', 'kernel'
FROM seed_epoch WHERE i NOT BETWEEN 20 AND 29;

-- Server 2 (reference): θ ≈ −50 µs, δ = 800 µs, u = 400 µs.
INSERT INTO ntp_sample (t, t_ns, server_id, epoch, addr, offset_ns, delay_ns, uncertainty_ns,
                        root_delay_ns, root_disp_ns, stratum, li, refid, unsync, tx_src, rx_src)
SELECT ts, ns, 2, epoch, '192.0.2.20',
       -50000 + (i % 4) * 500, 800000, 400000,
       1000000, 20000, 2, 0, '\xc0000201'::bytea, false, 'kernel', 'kernel'
FROM seed_epoch;

-- Server 3: θ ≈ +80 µs, δ = 1 ms, u = 500 µs; i = 35…44 missing.
INSERT INTO ntp_sample (t, t_ns, server_id, epoch, addr, offset_ns, delay_ns, uncertainty_ns,
                        root_delay_ns, root_disp_ns, stratum, li, refid, unsync, tx_src, rx_src)
SELECT ts, ns, 3, epoch, '192.0.2.30',
       80000 + (i % 3) * 700 + (i % 7) * 300, 1000000, 500000,
       0, 10000, 1, 0, '\x50505300'::bytea, false, 'kernel', 'kernel'
FROM seed_epoch WHERE i NOT BETWEEN 35 AND 44;

-- Δ of servers 1 and 3 vs the reference as the comparer computes it
-- (internal/compare ModeB): Δ = θ − θ_ref, u = u + u_ref, stamped with the
-- epoch start. The newest is Δ = 173456 ns ± 1 000 000 ns.
INSERT INTO comparison (t, t_ns, epoch, server_id, mode, ref_server_id, delta_ns, u_ns, reason, members)
SELECT to_timestamp(a.epoch * 64), a.epoch * 64000000000, a.epoch, a.server_id, 'reference', 2,
       a.offset_ns - b.offset_ns, a.uncertainty_ns + b.uncertainty_ns, '', 0
FROM ntp_sample a JOIN ntp_sample b ON b.server_id = 2 AND b.epoch = a.epoch
WHERE a.server_id IN (1, 3);

-- Status, evaluated for the newest epoch (as_of = its start).
INSERT INTO server_status_current (server_id, state, reason, within_uncertainty, limit_basis, as_of_ns, evaluated_ns)
SELECT 1, 'synchronized', '', '{delta}'::text[], 'delta_reference', e0 * 64000000000, e0 * 64000000000 + 5000000000
FROM seed_now
UNION ALL
SELECT 2, 'outside_limit', 'δ above limit', '{}'::text[], '', e0 * 64000000000, e0 * 64000000000 + 5000000000
FROM seed_now
UNION ALL
SELECT 3, 'synchronized', '', '{}'::text[], '', e0 * 64000000000, e0 * 64000000000 + 5000000000
FROM seed_now;

INSERT INTO status_event (t, t_ns, server_id, state, reason)
SELECT ts, (extract(epoch FROM ts) * 1000000)::bigint * 1000, sid, st, rs
FROM seed_now, LATERAL (VALUES
  (1, t0 - interval '3 days', 'refclock_degraded', 'refclock substate gpsTracking'),
  (1, t0 - interval '2 days', 'synchronized', ''),
  (2, t0 - interval '1 day', 'synchronized', ''),
  (2, t0 - interval '2 hours', 'outside_limit', 'δ above limit')) AS e(sid, ts, st, rs);

-- SNMP (server 1 only). Identifiers and position are stored, and hidden
-- by the target's defaults.
INSERT INTO snmp_target (server_id, enabled, version, detected_profile, hide_position, hide_identifiers)
VALUES (1, true, '2c', 'ltng', true, true);

INSERT INTO snmp_latest (server_id, t_ns, profile, snapshot)
SELECT 1, ns, 'ltng', jsonb_build_object(
  'profile', 'ltng',
  'at_ns', ns::text,
  'device', jsonb_build_object('serial', 'SN-E2E-0001', 'firmware', 'fw-e2e-7.08', 'sys_descr', 'LANTIME e2e'),
  'refclocks', jsonb_build_array(jsonb_build_object(
    'index', 1, 'model', 'GPS180', 'family', 'gps', 'family_source', 'MIB', 'active_family', 'gps',
    'usage', 'primary', 'state', 'synchronized', 'substate', 'gpsSync',
    'sats_good', 9, 'sats_in_view', 12, 'tdop', '0.8', 'pdop', '1.4',
    'position', jsonb_build_object('latitude', '52.1234 N', 'longitude', '9.8765 E', 'altitude_m', 120))),
  'ntp', jsonb_build_object('state', 'synchronized', 'stratum', 1, 'refclock_name', 'GPS180',
                            'refclock_offset_ns', -3000, 'version', 'ntpd-e2e-4.2.8'),
  'clients', 42, 'todays_clients', 1234,
  'requests_last_minute', '600',
  'psu', jsonb_build_array(jsonb_build_object('index', 1, 'status', 'up'),
                           jsonb_build_object('index', 2, 'status', 'up')),
  'temp_c', 38,
  'links', jsonb_build_array(jsonb_build_object('index', 1, 'state', 'up')),
  'alarms', 'current pending alarms: 25,79')
FROM (SELECT (extract(epoch FROM t0 - interval '20 seconds') * 1000000)::bigint * 1000 AS ns FROM seed_now) s;

-- Refclock offset: an exact int row every minute, plus text rows (the
-- device's string, written on change) that the UI must ignore.
INSERT INTO snmp_metric (t, t_ns, server_id, key, idx, int_v, text_v)
SELECT ts, (extract(epoch FROM ts) * 1000000)::bigint * 1000, 1, 'mbgLtNgNtpRefclockOffset', '0',
       -3000 + (i % 4) * 1000, NULL
FROM seed_now, generate_series(0, 50) AS i, LATERAL (SELECT t0 - make_interval(secs => i * 60 + 20) AS ts) x;
INSERT INTO snmp_metric (t, t_ns, server_id, key, idx, int_v, text_v)
SELECT ts, (extract(epoch FROM ts) * 1000000)::bigint * 1000 + 1, 1, 'mbgLtNgNtpRefclockOffset', '0',
       NULL, '-0.003'
FROM seed_now, generate_series(0, 50, 10) AS i, LATERAL (SELECT t0 - make_interval(secs => i * 60 + 20) AS ts) x;

-- MEINBERG-OS refclock offset rows (integer ns, refclock table row 1) for
-- the microSync card test, which serves server 1 an mbgos snapshot; the
-- LANTIME snapshot never reads this key.
INSERT INTO snmp_metric (t, t_ns, server_id, key, idx, int_v, text_v)
SELECT ts, (extract(epoch FROM ts) * 1000000)::bigint * 1000, 1, 'mbgOsNtpRefclkOffset', '1',
       -3000 + (i % 2) * 1000, NULL
FROM seed_now, generate_series(0, 9) AS i, LATERAL (SELECT t0 - make_interval(secs => i * 60 + 20) AS ts) x;

INSERT INTO ntp_req_rate (t, t_ns, server_id, rate, window_ns)
SELECT ts, (extract(epoch FROM ts) * 1000000)::bigint * 1000, 1, 10 + (i % 4) * 0.25, 60000000000
FROM seed_now, generate_series(0, 50) AS i, LATERAL (SELECT t0 - make_interval(secs => i * 60 + 20) AS ts) x;

-- Site title: the header brand and the document title show it.
INSERT INTO setting (key, value, updated_ns) VALUES ('site_title', 'E2E Time Lab', 0);

-- Dashboard content. The text carries raw HTML, which the server's
-- Markdown renderer drops.
INSERT INTO dashboard_link (position, title, url) VALUES
  (1, 'Operator status page', 'https://status.e2e.invalid/'),
  (2, 'NTP pool', 'https://www.ntppool.org/');
INSERT INTO dashboard_text (position, markdown) VALUES
  (1, E'## About this monitor\n\nThis monitor is **operated** by the end-to-end suite.\n\n<script>window.__pwned = 1</script><span class="raw">raw span</span>\n\n- first item\n- second item\n');

-- Graph definitions: two public (listed in the gallery, served as PNG) and
-- one private (never listed, 404 like an unknown slug).
INSERT INTO graph_definition (slug, type, server_ids, default_range, title, public, created_ns) VALUES
  ('lab-offset', 'offset', '{1,3}', '24h', 'Lab offset', true, 0),
  ('lab-stability', 'stability', '{1}', '1h', 'Lab TDEV', true, 0),
  ('private-graph', 'comparison', '{1}', '1h', 'Private comparison', false, 0);

COMMIT;

-- The servers above were inserted with explicit ids: move the id sequence
-- past them, so a server added through the admin area gets a free id.
SELECT setval(pg_get_serial_sequence('server', 'id'), (SELECT max(id) FROM server));
