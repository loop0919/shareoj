-- ADR 0055. Installing these functions does not change any problem.
SET LOCAL lock_timeout = '5s';

CREATE FUNCTION replace_judge_code_runtime(draft jsonb, old_runtime text, new_runtime text)
RETURNS jsonb LANGUAGE sql IMMUTABLE STRICT AS $$
    WITH RECURSIVE paths(i, path) AS (VALUES
        (1, '{checker,runtime}'::text[]), (2, '{interactor,runtime}'), (3, '{runTwice,runtime}'),
        (4, '{scoring,aggregator,runtime}'), (5, '{generators,validation,runtime}'),
        (6, '{generators,input,runtime}'), (7, '{generators,output,runtime}')
    ), changed(i, body) AS (
        SELECT 0, draft
        UNION ALL
        SELECT p.i, CASE WHEN old_runtime <> '' AND new_runtime <> '' AND body #>> p.path = old_runtime
            THEN jsonb_set(body, p.path, to_jsonb(new_runtime), false) ELSE body END
        FROM changed c JOIN paths p ON p.i = c.i + 1
    )
    SELECT body FROM changed ORDER BY i DESC LIMIT 1
$$;

CREATE FUNCTION replace_judge_code_runtimes(old_runtime text, new_runtime text)
RETURNS bigint LANGUAGE plpgsql STRICT AS $$
DECLARE problems bigint;
        contests_changed bigint;
BEGIN
    UPDATE problem_drafts SET
        draft = replace_judge_code_runtime(draft,old_runtime,new_runtime),
        published_draft = replace_judge_code_runtime(published_draft,old_runtime,new_runtime),
        scheduled_draft = replace_judge_code_runtime(scheduled_draft,old_runtime,new_runtime)
    WHERE draft IS DISTINCT FROM replace_judge_code_runtime(draft,old_runtime,new_runtime)
       OR published_draft IS DISTINCT FROM replace_judge_code_runtime(published_draft,old_runtime,new_runtime)
       OR scheduled_draft IS DISTINCT FROM replace_judge_code_runtime(scheduled_draft,old_runtime,new_runtime);
    GET DIAGNOSTICS problems = ROW_COUNT;
    UPDATE contest_problems SET draft = replace_judge_code_runtime(draft,old_runtime,new_runtime)
    WHERE draft IS DISTINCT FROM replace_judge_code_runtime(draft,old_runtime,new_runtime);
    GET DIAGNOSTICS contests_changed = ROW_COUNT;
    RETURN problems + contests_changed;
END
$$;

ALTER TABLE notifications DROP CONSTRAINT notifications_kind_check;
ALTER TABLE notifications ADD CONSTRAINT notifications_kind_check CHECK (kind IN ('favorite','first_accept','tester','user_editorial','contest_setter','clarification_question','clarification_answer','clarification_published','contest_results','rejudge','runtime_replacement'));
