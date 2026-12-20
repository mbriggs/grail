-- name: countsInstalled :one
-- params: repair string
-- result: installed bool
SELECT count(*)=3 AS installed FROM sqlite_schema
WHERE type='trigger' AND tbl_name='messages'
AND name IN ('count_message','uncount_message','move_message')
AND instr(:repair,sql||';')>0;

-- name: dropCountTrigger :exec
DROP TRIGGER IF EXISTS count_message;

-- name: dropUncountTrigger :exec
DROP TRIGGER IF EXISTS uncount_message;

-- name: dropMoveTrigger :exec
DROP TRIGGER IF EXISTS move_message;
