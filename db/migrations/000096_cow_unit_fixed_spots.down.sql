-- Drops the CoW FIXED spot table (slice 11b) and every spot in it. Spots are
-- display only; the Driver GPS readings that Driver spots created stay in
-- cow_unit_telemetry.
DROP TABLE IF EXISTS cow_unit_fixed_spots;
