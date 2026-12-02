-- V71: backoffice roles become admin / approver / reviewer.
-- publisher -> admin (so the existing account keeps full access), editor -> reviewer.

ALTER TABLE admin_users DROP CONSTRAINT IF EXISTS admin_users_role_check;

UPDATE admin_users SET role = 'admin'    WHERE role = 'publisher';
UPDATE admin_users SET role = 'reviewer' WHERE role = 'editor';

ALTER TABLE admin_users ALTER COLUMN role SET DEFAULT 'reviewer';
ALTER TABLE admin_users
    ADD CONSTRAINT admin_users_role_check CHECK (role IN ('admin', 'approver', 'reviewer'));
