-- Every closed round has a row even for an absent viewer. Staff count once for the entire round.
, slots AS (
    SELECT f.scheduled_at,f.slot,f.kind,f.reveal_at,p.id,p.owner_id AS author
    FROM featured_slots f LEFT JOIN problems p ON p.id=f.problem_id
    WHERE f.reveal_at<=now() AND f.scheduled_at>=@start AND f.scheduled_at<@end
), entries AS (
    SELECT f.scheduled_at,f.slot,r.owner_id,
        max(CASE WHEN r.status='DONE' AND submission_full_score(r.result) THEN 3
            WHEN r.status='DONE' AND (r.result->'scoring'->>'score')::bigint>0 THEN 2 ELSE 1 END) AS outcome
    FROM slots f JOIN runs r ON r.problem_id=f.id AND r.contest_id IS NULL
        AND r.created_at>=f.scheduled_at AND r.created_at<f.reveal_at
    GROUP BY 1,2,3
    UNION ALL SELECT scheduled_at,slot,author,4 FROM slots WHERE author IS NOT NULL
    UNION ALL SELECT f.scheduled_at,f.slot,t.owner_id,4 FROM slots f
        JOIN problem_testers t ON t.problem_id=f.id AND t.created_at<=f.scheduled_at
)
SELECT f.scheduled_at,f.slot,f.kind,coalesce(f.id::text,''),coalesce(f.author,''),
       coalesce(e.owner_id,''),coalesce(e.outcome,0)
FROM slots f LEFT JOIN entries e USING(scheduled_at,slot)
ORDER BY f.scheduled_at,f.slot
