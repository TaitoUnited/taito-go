-- used by: create

SELECT format('CREATE ROLE %I', :'dbuserapp')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'dbuserapp')
\gexec
ALTER ROLE :"dbuserapp" WITH LOGIN PASSWORD :'passwordapp'
  NOSUPERUSER NOCREATEDB NOCREATEROLE CONNECTION LIMIT 40;
ALTER ROLE :"dbuserapp" SET statement_timeout = '60s';

SELECT format('CREATE ROLE %I', :'dbusermgr')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'dbusermgr')
\gexec
ALTER ROLE :"dbusermgr" WITH LOGIN PASSWORD :'passwordbuild'
  NOSUPERUSER CREATEDB NOCREATEROLE CONNECTION LIMIT 40;
ALTER ROLE :"dbusermgr" SET statement_timeout = '10min';

-- TODO: only needed when mgr account is used instead of developers personal account
GRANT pg_signal_backend TO :"dbusermgr";
