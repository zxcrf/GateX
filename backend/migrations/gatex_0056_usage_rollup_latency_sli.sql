-- GateX: the ratio-based latency SLI of the operations report (#199), the long
-- tail perception the additive TTFT mean cannot show after #196 removed the
-- percentile scans.
--
--   ttft_le_1000_count  samples whose right-censored TTFT is <= 1000 ms (fast)
--   ttft_gt_3000_count  samples whose right-censored TTFT is  > 3000 ms (slow)
--
-- Both are additive counts over the same right-censored TTFT the tables already
-- sum in ttft_sum_ms / ttft_samples (a stream that ended without a first token
-- counts its duration), so the denominator is the existing ttft_samples and a
-- rate is one division of two summed columns: ttft_le_1000_count / ttft_samples
-- and ttft_gt_3000_count / ttft_samples. A row group written before this
-- migration carries 0 in both counters while ttft_samples is non-zero; the read
-- side reports its rate as null (never 0%), and rebuilding the slice fills it.
--
-- ALTER TABLE on a partitioned parent recurses to every existing leaf partition
-- and the column list every later partition inherits, so one statement per
-- table keeps the whole family consistent. Idempotent and immutable once
-- released.

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_usage_hourly
  ADD COLUMN IF NOT EXISTS ttft_le_1000_count BIGINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS ttft_gt_3000_count BIGINT NOT NULL DEFAULT 0;

ALTER TABLE gatex_usage_daily
  ADD COLUMN IF NOT EXISTS ttft_le_1000_count BIGINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS ttft_gt_3000_count BIGINT NOT NULL DEFAULT 0;

COMMENT ON COLUMN gatex_usage_hourly.ttft_le_1000_count IS
  'Samples whose right-censored TTFT is <= 1000 ms; divided by ttft_samples for the fast-response rate.';
COMMENT ON COLUMN gatex_usage_hourly.ttft_gt_3000_count IS
  'Samples whose right-censored TTFT is > 3000 ms; divided by ttft_samples for the slow-request share.';
COMMENT ON COLUMN gatex_usage_daily.ttft_le_1000_count IS
  'Samples whose right-censored TTFT is <= 1000 ms, summed from the hourly layer.';
COMMENT ON COLUMN gatex_usage_daily.ttft_gt_3000_count IS
  'Samples whose right-censored TTFT is > 3000 ms, summed from the hourly layer.';
