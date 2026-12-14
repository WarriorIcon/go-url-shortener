-- The migration checks the intended login before commit. Readiness uses the
-- current connection. Inspect metadata only, even if the table is empty.
WITH login AS (
    SELECT coalesce(nullif($1::text, '')::name, current_user) AS role_name
), cols AS (
    SELECT attnum, attname, attnotnull, atthasdef, attidentity, attgenerated,
           format_type(atttypid, atttypmod) AS column_type
    FROM pg_catalog.pg_attribute
    WHERE attrelid = 'public.links'::regclass AND attnum > 0 AND NOT attisdropped
)
SELECT
    (SELECT count(*) = 3 FROM cols
     WHERE attnotnull AND attgenerated = '' AND attidentity = '' AND (
        (attname = 'code' AND column_type = 'character varying(12)') OR
        (attname = 'url' AND column_type = 'text') OR
        (attname = 'created_at' AND column_type = 'timestamp with time zone' AND atthasdef)
     ))
    AND NOT EXISTS (
        -- Extra columns are safe if the API can omit them on INSERT.
        SELECT FROM cols WHERE attname NOT IN ('code', 'url', 'created_at')
          AND attnotnull AND NOT atthasdef AND attidentity = '' AND attgenerated = ''
    ) AS columns_ok,
    EXISTS (
        SELECT FROM pg_catalog.pg_constraint AS k
        JOIN cols ON cols.attname = 'code' AND k.conkey = ARRAY[cols.attnum]
        WHERE k.conrelid = 'public.links'::regclass
          AND k.contype = 'p' AND NOT k.condeferrable
    ) AS primary_key_ok,
    has_schema_privilege(role_name, 'public', 'USAGE')
        AND has_table_privilege(role_name, 'public.links', 'SELECT')
        AND has_table_privilege(role_name, 'public.links', 'INSERT') AS access_ok,
    NOT current_setting('transaction_read_only')::boolean AS writable
FROM login
