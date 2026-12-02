-- Safe only before any Driver document exists. Encrypted files on disk are
-- never touched by migrations.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_driver_documents) THEN
        RAISE EXCEPTION 'cannot roll back migration 86 while CoW Driver documents exist';
    END IF;
END
$$;
DROP TABLE cow_driver_documents;
