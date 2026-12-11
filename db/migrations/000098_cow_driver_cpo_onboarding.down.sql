-- DOWN refuses once CPO staff have created a Driver, kept a profile or
-- uploaded a document: the roster NOT NULL application rule cannot be
-- restored over staff-created rows, and the profile/document rows (and the
-- encrypted files they point to) would be lost.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_driver_workforce WHERE application_id IS NULL)
        OR EXISTS (SELECT 1 FROM cow_driver_profiles)
        OR EXISTS (SELECT 1 FROM cow_driver_labelled_documents) THEN
        RAISE EXCEPTION '000098 down refused: CPO-managed Driver data exists'
            USING ERRCODE = '55000';
    END IF;
END $$;

DROP TABLE cow_driver_labelled_documents;
DROP TABLE cow_driver_profiles;

ALTER TABLE cow_driver_workforce
    DROP CONSTRAINT chk_cow_driver_workforce_origin,
    ALTER COLUMN application_id SET NOT NULL;
