-- The runs CTE is in statistics.go. Filter first solves by period *after* grouping by problem.
, ac AS (
    SELECT owner_id, author, problem_id, created_at, (created_at AT TIME ZONE 'Asia/Tokyo')::date AS day,
           COALESCE(@languages::jsonb ->> runtime, runtime) AS language
    FROM runs WHERE status='DONE' AND submission_full_score(result)
), first_ac AS (
    SELECT owner_id, author, problem_id, min(created_at) AS first_at FROM ac GROUP BY 1,2,3
), solved AS (
    SELECT owner_id, count(*) AS n FROM first_ac WHERE first_at>=@start AND first_at<@end GROUP BY 1
), languages AS (
    SELECT owner_id, count(DISTINCT language) AS n FROM ac WHERE created_at>=@start AND created_at<@end GROUP BY 1
), days AS (
    SELECT owner_id,day,day - (row_number() OVER (PARTITION BY owner_id ORDER BY day))::int AS streak
    FROM ac WHERE created_at>=@start AND created_at<@end GROUP BY 1,2
), streaks AS (
    SELECT owner_id, count(*) AS n, max(day) AS last_day FROM days GROUP BY owner_id,streak
), activity AS (
    SELECT owner_id,sum(n) AS n,max(n) AS longest,max(n) FILTER (WHERE last_day>=(now() AT TIME ZONE 'Asia/Tokyo')::date-1) AS current
    FROM streaks GROUP BY 1
), solved_by AS (
    SELECT author AS owner_id,count(*) AS n,count(DISTINCT owner_id) AS people FROM first_ac GROUP BY author
), published AS (
    SELECT owner_id,count(*) AS n FROM problems WHERE published_at>=@start AND published_at<@end GROUP BY 1
), tested AS (
    SELECT t.owner_id,count(*) AS n FROM problems p JOIN problem_testers t ON t.problem_id=p.id
    WHERE greatest(p.published_at,t.created_at)>=@start AND greatest(p.published_at,t.created_at)<@end GROUP BY 1
), favorites AS (
    SELECT p.owner_id,count(*) AS n FROM problems p JOIN problem_favorites f ON f.problem_id=p.id
    JOIN active a ON a.owner_id=f.owner_id WHERE p.owner_id<>f.owner_id GROUP BY 1
)
SELECT a.owner_id, CASE WHEN a.rank_named THEN a.handle ELSE '' END,
    jsonb_build_object('solved',coalesce(s.n,0),'languages',coalesce(l.n,0),'acDays',coalesce(d.n,0),
        'longest',coalesce(d.longest,0),'current',coalesce(d.current,0),'published',coalesce(p.n,0),
        'tested',coalesce(t.n,0),'favorites',coalesce(f.n,0),'solvers',coalesce(b.n,0),'people',coalesce(b.people,0))
FROM active a LEFT JOIN solved s USING(owner_id) LEFT JOIN languages l USING(owner_id)
LEFT JOIN activity d USING(owner_id) LEFT JOIN published p USING(owner_id)
LEFT JOIN tested t USING(owner_id) LEFT JOIN favorites f USING(owner_id) LEFT JOIN solved_by b USING(owner_id)
