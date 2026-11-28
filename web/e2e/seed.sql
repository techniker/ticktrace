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
--   points interleave with each other's gaps. It has a device API source
--   (meinbergOS REST, synthetic microSync data): receiver, antenna,
--   satellites with their numbers, skyplot, system, and identifiers and a
--   position that stay hidden (no SNMP block, so both flags are off),
--   and the results of the signal environment analysis (an open event).

BEGIN;

-- Unix ns of a time (the seeded *_ns columns).
CREATE FUNCTION pg_temp.ns(ts timestamptz) RETURNS bigint LANGUAGE sql IMMUTABLE AS
$$ SELECT (extract(epoch FROM ts) * 1000000)::bigint * 1000 $$;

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

-- Device API (server 3). No password is stored and monitoring is off, so
-- nothing is ever requested from the (non-existent) host. The longest poll
-- interval keeps the seeded snapshot fresh (stale after three intervals)
-- however long the suite runs before the device API specs.
INSERT INTO device_api_target (server_id, enabled, base_url, username, poll_interval_s)
VALUES (3, true, 'https://ntp3.e2e.invalid', 'e2e-api-reader', 600);

INSERT INTO device_api_latest (server_id, t_ns, snapshot)
SELECT 3, ns, jsonb_build_object(
  'module', 'clk1',
  'receiver', jsonb_build_object(
    'model', 'GNS183', 'operation_mode', 'NORMAL OPERATION', 'clock_state', 'LOCKED',
    'clock_state_details', jsonb_build_array('Clock synchronized', 'Antenna connected', 'Oscillator warmed up'),
    'estimated_quality', '100 ns', 'estimated_quality_ns', 100, 'master_ref', 'GNSS1 (CLK1)',
    'holdover_state', 'Not in holdover',
    'oscillator', jsonb_build_object('type', 'OCXO HQ', 'warmed_up', true, 'dac_fine', 584, 'dac_calibration', -51),
    'satellites', jsonb_build_object('total_in_view', 33, 'total_used', 21, 'systems', jsonb_build_array(
      jsonb_build_object('type', 'GPS', 'in_view', 11, 'used', 6, 'used_ids', jsonb_build_array(1, 2, 8, 10, 27, 32)),
      jsonb_build_object('type', 'GLONASS', 'in_view', 10, 'used', 8, 'used_ids', jsonb_build_array(5, 6, 7, 12, 13, 20, 21, 22)),
      jsonb_build_object('type', 'BEIDOU', 'in_view', 0, 'used', 0, 'used_ids', jsonb_build_array()),
      jsonb_build_object('type', 'GALILEO', 'in_view', 12, 'used', 7, 'used_ids', jsonb_build_array(3, 8, 13, 15, 21, 23, 26))))),
  'antenna', jsonb_build_object('status', 'OK', 'connected', true, 'short_circuit', false, 'details', jsonb_build_array(
    jsonb_build_object('status', 'OK', 'temp_c', 1.5, 'supply_voltage_v', 4.324, 'supply_current_ma', 28.52,
      'delays', jsonb_build_array('22 ns', '28 ns'), 'gains_db', jsonb_build_array(37, 37),
      'center_frequency', '1207.50/1575.42 MHz', 'output_frequency', 'Direct (Unconverted)', 'software_revision', '1.07'))),
  'position', jsonb_build_object('latitude_deg', 51.4321, 'longitude_deg', 7.6543, 'altitude_m', 88, 'text', 'e2e-position'),
  'system', jsonb_build_object('model', 'microSync TRX200', 'cpu_pct', 8.74, 'ram_pct', 41.3, 'ram_size_mb', 1005,
    'load', jsonb_build_array(0.39, 0.33, 0.24), 'uptime_s', 93780,
    'power_supplies', jsonb_build_array(jsonb_build_object('index', 0, 'state', 'Power OK'), jsonb_build_object('index', 1, 'state', 'Power OK')),
    'psu_failed', 0),
  'skyplot', jsonb_build_object('satellites', jsonb_build_array(
    jsonb_build_object('system', 'GPS', 'sv', 1, 'azimuth_deg', 285, 'elevation_deg', 61, 'cn0_dbhz', 35, 'locked', true),
    jsonb_build_object('system', 'GPS', 'sv', 2, 'azimuth_deg', 20, 'elevation_deg', 80, 'cn0_dbhz', 47, 'locked', true),
    jsonb_build_object('system', 'GPS', 'sv', 8, 'azimuth_deg', 186, 'elevation_deg', 42, 'cn0_dbhz', 40, 'locked', true),
    jsonb_build_object('system', 'GPS', 'sv', 14, 'azimuth_deg', 300, 'elevation_deg', 5, 'cn0_dbhz', 18, 'locked', false),
    jsonb_build_object('system', 'GLONASS', 'sv', 5, 'azimuth_deg', 95, 'elevation_deg', 33, 'cn0_dbhz', 38, 'locked', true),
    jsonb_build_object('system', 'GLONASS', 'sv', 6, 'azimuth_deg', 140, 'elevation_deg', 15, 'cn0_dbhz', 29, 'locked', true),
    jsonb_build_object('system', 'GALILEO', 'sv', 3, 'azimuth_deg', 230, 'elevation_deg', 55, 'cn0_dbhz', 44, 'locked', true),
    jsonb_build_object('system', 'GALILEO', 'sv', 13, 'azimuth_deg', 60, 'elevation_deg', 25, 'cn0_dbhz', 26, 'locked', true))),
  'identifiers', jsonb_build_object('receiver_firmware', 'fw-e2e-1.36', 'receiver_serial', 'RCV-E2E-0001',
    'system_serial', 'SYS-E2E-0001', 'antenna_serials', jsonb_build_array('ANT-E2E-0001')))
FROM (SELECT (extract(epoch FROM t0 - interval '15 seconds') * 1000000)::bigint * 1000 AS ns FROM seed_now) s;

-- Device API series of server 3 over the last hour, one poll a minute.
INSERT INTO device_api_metric (t, t_ns, server_id, key, idx, value)
SELECT ts, (extract(epoch FROM ts) * 1000000)::bigint * 1000, 3, k, idx, v
FROM seed_now, generate_series(0, 55) AS i,
     LATERAL (SELECT t0 - make_interval(secs => i * 60 + 15) AS ts) x,
     LATERAL (VALUES
       ('antenna_temp_c', '', 1.5 + (i % 6) * 0.1),
       ('sats_used', 'gps', 6 + (i % 3)::float8),
       ('sats_used', 'glonass', 8 - (i % 2)::float8),
       ('sats_used', 'galileo', 7 + (i % 2)::float8),
       ('sats_used', 'beidou', 0),
       ('sats_used', 'total', 21),
       ('sats_in_view', 'total', 33),
       ('cn0_mean', 'gps', 40 + (i % 4)::float8),
       ('cn0_mean', 'galileo', 35 + (i % 3)::float8),
       ('cpu_pct', '', 8.5)) AS m(k, idx, v);

-- Signal environment of server 3 (internal/gnssenv). The analysis does
-- not run here (TICKTRACE_NO_MONITOR), so its results are seeded: twelve
-- synthetic satellites (no real sky), a baseline for their cells, the
-- analysis state (baseline ready, first observation 9 days ago), the
-- interference index of the last three hours with a drop in the last six
-- minutes, an open wideband event and two earlier narrowband ones, and the
-- precomputed sky maps of the three windows (an obstruction-like sector in
-- the south-west, one multipath-like cell).
CREATE TEMP TABLE seed_sats ON COMMIT DROP AS
SELECT * FROM (VALUES
  ('GPS', 1, 70, 20, 47), ('GPS', 2, 50, 120, 45), ('GPS', 3, 35, 200, 41), ('GPS', 4, 25, 300, 38),
  ('GALILEO', 5, 60, 80, 46), ('GALILEO', 6, 20, 160, 37),
  ('GLONASS', 7, 65, 10, 45), ('GLONASS', 8, 45, 100, 43), ('GLONASS', 9, 30, 220, 39), ('GLONASS', 10, 18, 330, 36),
  ('BEIDOU', 11, 75, 40, 46), ('BEIDOU', 12, 55, 140, 44)) AS v(system, sv, el, az, cn0);

-- One old observation (the data span) and the last ten minutes, one a
-- minute; the last six minutes 8 dB down on every signal.
INSERT INTO gnss_obs (t, server_id, system, sv, azimuth, elevation, cn0, locked, pr_res, source)
SELECT date_trunc('second', t0) - interval '9 days', 3, system, sv, az, el, cn0, true, NULL, 'history' FROM seed_now, seed_sats;
INSERT INTO gnss_obs (t, server_id, system, sv, azimuth, elevation, cn0, locked, pr_res, source)
SELECT date_trunc('second', t0) - make_interval(mins => m), 3, system, sv, az, el,
       cn0 - CASE WHEN m < 6 THEN 8 ELSE 0 END, true, 3 + sv % 4, 'poll'
FROM seed_now, seed_sats, generate_series(0, 9) AS m;

INSERT INTO gnss_baseline (server_id, system, el_bin, az_bin, cn0, n)
SELECT 3, system, LEAST(el / 5, 17), (az / 10) % 36, cn0, 400 FROM seed_sats
UNION ALL
SELECT 3, system, LEAST(el / 5, 17), -1, cn0, 900 FROM seed_sats;

INSERT INTO gnss_env_state (server_id, baseline_ns, baseline_days, cursor_ns, detector, rho_base)
SELECT 3, (extract(epoch FROM t0 - interval '10 minutes') * 1000000)::bigint * 1000, 14,
       (extract(epoch FROM t0) * 1000000)::bigint * 1000, '{}'::jsonb, 0.62
FROM seed_now;

INSERT INTO device_api_metric (t, t_ns, server_id, key, idx, value)
SELECT ts, (extract(epoch FROM ts) * 1000000)::bigint * 1000, 3, 'gnss_interference_db', g,
       CASE WHEN i < 6 THEN -8 - (i % 2) * 0.4 + o ELSE ((i * 7) % 5) * 0.3 - 0.6 + o END
FROM seed_now, generate_series(0, 179) AS i, (VALUES ('l1', 0.0), ('g1', -1.2), ('b1', 1.1)) AS gv(g, o),
     LATERAL (SELECT date_trunc('second', t0) - make_interval(mins => i) AS ts) x;

INSERT INTO gnss_event (server_id, start_ns, end_ns, last_ns, worst_db, groups, groups_seen, kind, locks_dropped, used_dropped, n_obs)
SELECT 3, pg_temp.ns(t0 - interval '6 minutes'), NULL, pg_temp.ns(t0), -8.4, '{L1,G1,B1}'::text[], '{L1,G1,B1}'::text[], 'wideband', true, false, 6 FROM seed_now
UNION ALL
SELECT 3, pg_temp.ns(t0 - interval '5 hours'), pg_temp.ns(t0 - interval '4 hours 50 minutes'), pg_temp.ns(t0 - interval '4 hours 51 minutes'), -6.8,
       '{G1}'::text[], '{L1,G1,B1}'::text[], 'narrowband', false, false, 9 FROM seed_now
UNION ALL
SELECT 3, pg_temp.ns(t0 - interval '3 days'), pg_temp.ns(t0 - interval '3 days' + interval '4 minutes'), pg_temp.ns(t0 - interval '3 days' + interval '3 minutes'), -7.1,
       '{L1}'::text[], '{L1,G1}'::text[], 'narrowband', false, true, 4 FROM seed_now;

INSERT INTO gnss_env_map (server_id, window_s, computed_ns, payload)
SELECT 3, w, pg_temp.ns(t0 - interval '10 minutes'), jsonb_build_object(
  'computed_ns', pg_temp.ns(t0 - interval '10 minutes')::text,
  'cells', (SELECT jsonb_agg(jsonb_build_object(
      'el_bin', el, 'az_bin', az,
      'deficit_db', CASE WHEN az BETWEEN 19 AND 23 AND el < 5 THEN 12.5 - el
                         WHEN el = 7 AND az = 4 THEN 5.2
                         ELSE round((((el * 7 + az * 3) % 9) * 0.35)::numeric, 1) + CASE WHEN el < 3 THEN 2.5 ELSE 0 END END,
      'n', CASE WHEN el = 17 THEN 6 ELSE 120 + el * 10 END,
      'lock_ratio', CASE WHEN az BETWEEN 19 AND 23 AND el < 5 THEN 0.42 ELSE 0.98 END,
      'pr_res_rms', CASE WHEN el = 7 AND az = 4 THEN 48 ELSE 11 END,
      'class', CASE WHEN az BETWEEN 19 AND 23 AND el < 5 THEN 'obstruction' WHEN el = 7 AND az = 4 THEN 'multipath' END,
      'thin', el = 17,
      'systems', jsonb_build_array('GPS'))) FROM generate_series(0, 17) AS el, generate_series(0, 35) AS az),
  'worst_cells', jsonb_build_array(
      jsonb_build_object('el_bin', 0, 'az_bin', 21, 'deficit_db', 12.5, 'n', 120, 'lock_ratio', 0.42, 'pr_res_rms', 11, 'class', 'obstruction', 'systems', jsonb_build_array('GPS')),
      jsonb_build_object('el_bin', 7, 'az_bin', 4, 'deficit_db', 5.2, 'n', 190, 'lock_ratio', 0.98, 'pr_res_rms', 48, 'class', 'multipath', 'systems', jsonb_build_array('GPS'))),
  'worst_sats', jsonb_build_array(jsonb_build_object('system', 'GPS', 'sv', 4, 'median_db', -3.1, 'n', 640)),
  'coverage', jsonb_build_object('observations', w / 45, 'poll_share', 0.52, 'history_share', 0.48, 'gaps', 1,
      'largest_gap_s', 840, 'gap_s', 840, 'first_ns', 0, 'last_ns', 0),
  'repeatability', jsonb_build_object('value', 0.68, 'sats', 8))
FROM seed_now, unnest(ARRAY[86400, 604800, 1209600]) AS w;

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
