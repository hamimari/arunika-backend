-- V77: Kenal Angka numbers up to 99, added in the backoffice. Tebalkan records
-- the number traced, not its digits, so 12 and 21 are kept apart.

ALTER TABLE angka_numbers DROP CONSTRAINT IF EXISTS angka_numbers_value_check;
ALTER TABLE angka_numbers ADD CONSTRAINT angka_numbers_value_check CHECK (value BETWEEN 0 AND 99);

ALTER TABLE angka_tracing_progress DROP CONSTRAINT IF EXISTS angka_tracing_progress_digit_check;
ALTER TABLE angka_tracing_progress ADD CONSTRAINT angka_tracing_progress_digit_check CHECK (digit BETWEEN 0 AND 99);

-- 10 was done when both 1 and 0 were recorded; give it its own record.
INSERT INTO angka_tracing_progress (child_id, digit, completed_at)
SELECT child_id, 10, MAX(completed_at)
FROM angka_tracing_progress
WHERE digit IN (0, 1)
GROUP BY child_id
HAVING COUNT(*) = 2
ON CONFLICT (child_id, digit) DO NOTHING;
