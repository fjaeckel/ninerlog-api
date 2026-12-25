-- Remove an account's email records together with the account.
--
-- email_delivery_events.user_id is ON DELETE SET NULL and email_suppressions
-- has no user reference, so both kept the address of a deleted account. The
-- trigger covers every path that deletes a users row.

CREATE OR REPLACE FUNCTION delete_user_email_records() RETURNS TRIGGER AS $$
BEGIN
    DELETE FROM email_delivery_events
    WHERE user_id = OLD.id OR recipient = LOWER(BTRIM(OLD.email));

    DELETE FROM email_suppressions
    WHERE email = LOWER(BTRIM(OLD.email));

    RETURN OLD;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER delete_user_email_records
    BEFORE DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION delete_user_email_records();
