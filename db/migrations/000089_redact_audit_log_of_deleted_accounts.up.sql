-- Remove a deleted account's name and email address from the admin audit log.
--
-- target_user_id is ON DELETE SET NULL, while details kept both. The entry
-- stays, with the account's former id. The trigger covers every path that
-- deletes a users row.

CREATE OR REPLACE FUNCTION redact_audit_log_of_deleted_account() RETURNS TRIGGER AS $$
BEGIN
    UPDATE admin_audit_log
    SET details = (details - 'email' - 'name') || jsonb_build_object('deletedUserId', OLD.id)
    WHERE target_user_id = OLD.id AND jsonb_typeof(details) = 'object';

    RETURN OLD;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER redact_audit_log_of_deleted_account
    BEFORE DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION redact_audit_log_of_deleted_account();

UPDATE admin_audit_log
SET details = details - 'email' - 'name'
WHERE target_user_id IS NULL AND jsonb_typeof(details) = 'object';
