-- Lists relation values that hold the id of a record that doesn't exist.
-- It only reads. See "Orphaned relation values" in docs/OPERATIONS.md.
--
--   psql "$DATABASE_URL" -X -v ON_ERROR_STOP=1 -f scripts/check-orphaned-relations.sql
--
-- To list up to 5 ids of the affected records (they can be personal data):
--
--   PGOPTIONS="-c ruxbase.sample=5" psql ...
--
-- The file has no psql commands, so other clients can run it too.

BEGIN;
SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY;
SET LOCAL statement_timeout = '15min';
SET LOCAL lock_timeout = '2s';
-- fail instead of counting only the rows that a row level security policy shows
SET LOCAL row_security = off;

-- the findings are kept in a setting of this transaction: nothing is created
DO $check$
DECLARE
    sample constant int := greatest(coalesce(nullif(current_setting('ruxbase.sample', true), '')::int, 0), 0);
    found jsonb := '[]';
    item record;
    target record;
    source_table regclass;
    records bigint;
    ids bigint;
    examples text[];
    note text;
    missing boolean;
BEGIN
    -- relation fields of the collections
    FOR item IN
        SELECT c.name AS collection, f.value ->> 'name' AS field, f.value ->> 'collectionId' AS target_id
        FROM _collections c
        CROSS JOIN LATERAL jsonb_array_elements(c.fields::jsonb) AS f(value)
        WHERE c.type <> 'view' AND f.value ->> 'type' = 'relation'
        ORDER BY 1, 2
    LOOP
        records := NULL;
        ids := NULL;
        examples := NULL;
        note := '';
        source_table := to_regclass(quote_ident(item.collection));
        SELECT c.name INTO target FROM _collections c WHERE c.id = item.target_id;

        IF source_table IS NULL THEN
            note := 'not checked: the table is missing';
        ELSIF NOT EXISTS (SELECT FROM pg_attribute a WHERE a.attrelid = source_table
                AND a.attname = item.field AND NOT a.attisdropped) THEN
            note := 'not checked: the column is missing';
        ELSIF to_regclass(quote_ident(target.name)) IS NULL THEN
            note := 'not checked: the target collection is missing';
        ELSE
            -- a single relation is a text column, a multiple one a JSON array
            EXECUTE format($query$
                SELECT count(DISTINCT s.id), count(DISTINCT v.value),
                    array_agg(DISTINCT s.id::text) FILTER (WHERE $1 > 0)
                FROM %1$s s
                CROSS JOIN LATERAL jsonb_array_elements_text(
                    CASE jsonb_typeof(to_jsonb(s.%2$I))
                        WHEN 'array' THEN to_jsonb(s.%2$I)
                        ELSE jsonb_build_array(to_jsonb(s.%2$I))
                    END) AS v(value)
                WHERE v.value <> ''
                    AND NOT EXISTS (SELECT 1 FROM %3$I t WHERE t.id = v.value)
                $query$, source_table, item.field, target.name)
            INTO records, ids, examples USING sample;
        END IF;

        found := found || jsonb_build_object(
            'collection', item.collection, 'field', item.field,
            'target_collection', coalesce(target.name, item.target_id),
            'records', records, 'missing_ids', ids,
            'sample_record_ids', array_to_string(examples[1:sample], ' '), 'note', note);
    END LOOP;

    -- the system collections point to an auth record with two text columns
    FOR item IN
        SELECT c.name AS collection FROM _collections c
        WHERE c.name IN ('_authOrigins', '_externalAuths', '_mfas', '_otps')
            AND to_regclass(quote_ident(c.name)) IS NOT NULL
        ORDER BY 1
    LOOP
        FOR target IN EXECUTE format(
            'SELECT DISTINCT s."collectionRef" AS id, c.name FROM %I s
             LEFT JOIN _collections c ON c.id = s."collectionRef" ORDER BY 1', item.collection)
        LOOP
            -- without a target every row of that reference is an orphan
            missing := to_regclass(quote_ident(target.name)) IS NULL;
            EXECUTE format(
                'SELECT count(*), count(DISTINCT s."recordRef"),
                    array_agg(s.id::text ORDER BY s.id) FILTER (WHERE $2 > 0)
                 FROM %I s WHERE s."collectionRef" = $1', item.collection)
                || CASE WHEN missing THEN ''
                    ELSE format(' AND NOT EXISTS (SELECT 1 FROM %I t WHERE t.id = s."recordRef")', target.name) END
            INTO records, ids, examples USING target.id, sample;

            found := found || jsonb_build_object(
                'collection', item.collection, 'field', 'recordRef',
                'target_collection', coalesce(target.name, target.id),
                'records', records, 'missing_ids', ids,
                'sample_record_ids', array_to_string(examples[1:sample], ' '),
                'note', CASE WHEN missing THEN 'the target collection is missing' ELSE '' END);
        END LOOP;
    END LOOP;

    PERFORM set_config('ruxbase.orphans', found::text, true);
END
$check$;

SELECT *
FROM jsonb_to_recordset(current_setting('ruxbase.orphans')::jsonb) AS r(
    collection text, field text, target_collection text,
    records bigint, missing_ids bigint, sample_record_ids text, note text)
ORDER BY records DESC NULLS FIRST, collection, field, target_collection;

COMMIT;
