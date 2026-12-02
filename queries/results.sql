-- name: MergeResults :exec
-- A solved day never un-solves (an old device's unsolved entry can't undo it); otherwise the latest write wins, so a
-- later solve (at another level, say) replaces an earlier one. A day once played on time stays on time (late only
-- while every write says late). src/progress.ts's record() keeps the same rules.
INSERT INTO results (user_id, day, game, seconds, done, level, late)
SELECT @user_id::uuid, unnest(@days::text[])::date, unnest(@games::text[]), unnest(@seconds::int[]),
       unnest(@dones::boolean[]), unnest(@levels::text[]), unnest(@lates::boolean[])
ON CONFLICT (user_id, day, game) DO UPDATE
SET seconds = EXCLUDED.seconds, done = EXCLUDED.done, level = EXCLUDED.level, late = results.late AND EXCLUDED.late,
    updated_at = now()
WHERE EXCLUDED.done OR NOT results.done;

-- name: ListResults :many
SELECT to_char(day, 'YYYY-MM-DD')::text AS day, game, seconds, done, level, late
FROM results WHERE user_id = $1 ORDER BY day, game;
